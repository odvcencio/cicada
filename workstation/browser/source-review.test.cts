// Keep the score usable when a check finds many issues or another window saves.
'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');

test('Code keeps the draft, the caret and Undo during checks and a conflict', {timeout:90000}, async t => {
  const base = process.env.CICADA_STUDIO_URL;
  assert.equal(new URL(base).hostname, '127.0.0.1');
  const {chromium} = require(process.env.CICADA_PLAYWRIGHT_MODULE || 'playwright');
  const browser = await chromium.launch({headless:true, executablePath:process.env.CICADA_CHROME_PATH, args:['--no-sandbox','--mute-audio']});
  t.after(() => browser.close(), {timeout:10000});
  const context = await browser.newContext({viewport:{width:1440,height:900}});
  context.setDefaultTimeout(15000);
  const state = async () => (await context.request.get(new URL('/api/state',base).href)).json();
  const before = await state();
  const saved = before.source.replace(/\r\n/g,'\n');
  assert.match(saved, /cicada-continuity-test: disposable fixture/);
  const page = await context.newPage();
  const errors:string[] = [];
  page.on('pageerror', error => errors.push(error.message));
  page.on('request', request => {
    if (/\/__actions\/.*launch/.test(request.url())) errors.push('F8 launched a scene');
  });
  await context.addCookies([{name:'cicada_panes',value:'1110',url:new URL(base).origin}]);
  await page.addInitScript(() => localStorage.setItem('studio:layout:codeSplit','false'));
  const editor = page.locator('#score textarea');
  const ready = async () => {
    await page.locator('#studio-shell[data-shell-actions=ready][data-score-focused=true]').waitFor();
    await editor.waitFor();
  };
  const kept = () => page.getByText('Recovery copy kept on this device. Use Save file to apply edits to the song.', {exact:true}).waitFor();
  const visible = async minHeight => {
    const rect = await editor.boundingBox();
    assert.ok(rect && rect.height >= minHeight, 'room to edit the score '+JSON.stringify(rect));
    assert.ok(rect.y+rect.height <= page.viewportSize().height, 'editor fits in the window');
    assert.ok(await page.evaluate(() => document.body.scrollWidth <= innerWidth), 'no extra page width');
  };
  await page.goto(new URL('/studio?region=code',base).href);
  await ready();
  const input = await editor.elementHandle();
  const extra = Array.from({length:48}, (_,i) => '// 🎧 check '+i+'\ntrack keys acid {}\n').join('');
  await editor.focus();
  await editor.evaluate(el => el.setSelectionRange(el.value.length, el.value.length));
  await page.keyboard.insertText(extra);
  await kept();
  const sourceAction = new URL('/__actions/source',base).href;
  const checked = page.waitForResponse(sourceAction);
  await page.getByRole('button',{name:'Check file',exact:true}).click();
  const response = await checked;
  assert.equal(response.status(),422);
  const {data} = await response.json();
  assert.equal(data.schema,'cicada.studio_check_file.v1');
  assert.ok(data.issues.length > 48);
  assert.equal(new Set(data.issues.map(issue => JSON.stringify(issue))).size, data.issues.length, 'unique diagnostics');
  const bar = page.getByRole('region',{name:'File check'});
  await bar.waitFor();
  assert.equal(await bar.locator('[data-issue-count]').textContent(),'1 / '+data.issues.length);
  assert.ok(await page.locator('.notices').evaluate(el => el.offsetHeight <= 108));
  await visible(420);
  assert.equal(await bar.locator('[data-issue-index]').count(),0,'no list built until opened');
  await bar.locator('summary').click();
  await bar.getByText('More issues',{exact:true}).click();
  await bar.locator('[data-issue-index="43"]').click();
  const text = saved+extra;
  const lines = text.split('\n');
  const at = async i => {
    const row = data.issues[i];
    const line = row.line-1;
    const offset = lines.slice(0,line).reduce((n,str) => n+str.length+1,0)
      + Array.from(lines[line]).slice(0,row.column-1).join('').length;
    assert.equal(await bar.locator('[data-issue-count]').textContent(),(i+1)+' / '+data.issues.length);
    const pos = await input.evaluate(el => [el.selectionStart,el.selectionEnd,el===document.activeElement,el.scrollTop>0]);
    assert.deepEqual(pos,[offset,offset,true,true]);
    assert.equal(await editor.inputValue(),text);
  };
  await at(43);
  await editor.press('F8');
  await at(44);
  await editor.press('Shift+F8');
  await at(43);
  await editor.press('ControlOrMeta+z');
  await bar.waitFor({state:'hidden'});
  assert.equal(await editor.inputValue(),saved);
  assert.equal((await state()).revision,before.revision);
  await page.getByText('No unsaved Code edits.',{exact:true}).waitFor();

  // Hold a real response across an edit. Its offsets refer to the previous text.
  let dispatch:()=>void, finish:()=>void;
  const pending = new Promise<void>(resolve => dispatch=resolve);
  const hold = new Promise<void>(resolve => finish=resolve);
  await page.route(sourceAction, async route => {
    const result = await route.fetch();
    dispatch();
    await hold;
    await route.fulfill({response:result});
  }, {times:1});
  await editor.fill(text);
  await page.getByRole('button',{name:'Check file',exact:true}).click();
  await pending;
  const draft = saved+'// uncommitted '+ 'long line '.repeat(150)+'\n'+'// local\n'.repeat(128);
  await editor.fill(draft);
  await page.evaluate(() => {
    document.addEventListener('gosx:form:result', function listen(e:CustomEvent) {
      if (!e.detail?.result?.data?.issues) return;
      document.removeEventListener('gosx:form:result',listen);
      document.body.setAttribute('data-reply','true');
    });
  });
  finish();
  await page.locator('body[data-reply=true]').waitFor();
  await kept();
  assert.equal(await bar.isVisible(),false);
  assert.equal(await editor.inputValue(),draft);

  // A different client saves a long score, leaving this private copy intact.
  const disk = saved+'// saved in another window\n'.repeat(256);
  const write = await context.request.post(sourceAction, {
    form: {
      csrf_token:await page.locator('input[name=csrf_token]').first().inputValue(),
      generation:await page.locator('#undo-form input[name=generation]').inputValue(),
      source_revision:await page.locator('#undo-form input[name=source_revision]').inputValue(),
      revision:before.revision, content:disk, __gosx_return_to:'/studio?tab=arrange'
    },
    maxRedirects:0
  });
  assert.equal(write.status(),303);
  await page.reload();
  await ready();
  const savedCopy = page.getByRole('region',{name:'Current file on disk'});
  await savedCopy.waitFor();
  assert.equal(await editor.inputValue(),draft);
  assert.equal((await savedCopy.textContent()).replace(/\r\n/g,'\n'),disk);
  assert.ok(await savedCopy.evaluate(el => el.scrollHeight > el.clientHeight));
  await visible(420);
  // The read-only pre must never style the highlight layer behind the input.
  const aligned = () => editor.evaluate(el => {
    const text = document.querySelector('#editor-highlight-content');
    const gutter = document.querySelector('#editor-line-numbers');
    const range = document.createRange();
    range.selectNodeContents(text);
    const first = range.getClientRects()[0];
    return first.left >= gutter.getBoundingClientRect().right &&
      Math.abs(first.left - el.getBoundingClientRect().left - parseFloat(getComputedStyle(el).paddingLeft)) < 2;
  });
  assert.ok(await aligned(), 'the highlighted text starts at the caret, past the line numbers');
  const width = (await editor.boundingBox()).width;
  assert.ok(width>=800 && (await savedCopy.boundingBox()).width>350);
  const comparison = page.locator('.score-comparison > details > summary');
  await editor.evaluate(el => el.setSelectionRange(el.value.length-60,el.value.length-50));
  await comparison.click();
  assert.ok((await editor.boundingBox()).width>width+300);
  assert.deepEqual(await editor.evaluate(el => [el.selectionStart,el.selectionEnd]),[draft.length-60,draft.length-50]);
  await comparison.click();
  await page.setViewportSize({width:390,height:810});
  await ready();
  await visible(180);
  assert.ok(await aligned(), 'comparison does not move the text over the phone gutter');
  assert.ok(await savedCopy.evaluate(el => el.clientHeight>=80 && el.scrollHeight>el.clientHeight));
  assert.equal(await editor.inputValue(),draft);
  await page.getByRole('button',{name:'Save combined draft'}).waitFor();
  await comparison.click();
  await visible(300);
  assert.equal((await state()).source.replace(/\r\n/g,'\n'),disk);
  assert.deepEqual(errors,[]);
});
