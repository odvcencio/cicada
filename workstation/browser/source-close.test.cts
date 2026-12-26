// A private checkpoint can still be in flight when a musician undoes an edit.
'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');

test('Undo and close forgets only this window’s draft, even across late checkpoints', {timeout:90000}, async t => {
  const base = process.env.CICADA_STUDIO_URL;
  assert.equal(new URL(base).hostname, '127.0.0.1');
  const {chromium} = require(process.env.CICADA_PLAYWRIGHT_MODULE || 'playwright');
  const browser = await chromium.launch({headless:true, executablePath:process.env.CICADA_CHROME_PATH, args:['--no-sandbox','--mute-audio']});
  t.after(() => browser.close(), {timeout:10000});
  const context = await browser.newContext({viewport:{width:1440,height:900}});
  context.setDefaultTimeout(15000);
  const errors:string[] = [];
  const state = async () => (await context.request.get(new URL('/api/state',base).href)).json();
  const before = await state();
  const saved = before.source.replace(/\r\n/g,'\n');
  assert.match(saved, /cicada-continuity-test: disposable fixture/);
  const checkpoint = new URL('/__actions/source-checkpoint',base).href;
  const open = async () => {
    const p = await context.newPage();
    p.on('pageerror', error => errors.push(error.message));
    await p.addInitScript(() => localStorage.removeItem('studio:layout:codeSplit'));
    await p.goto(new URL('/studio?region=code',base).href);
    await p.locator('#studio-shell[data-shell-actions=ready]').waitFor();
    const editor = p.locator('#score textarea');
    await editor.waitFor();
    const status = text => p.getByText(text,{exact:true}).waitFor();
    return {
      p, editor,
      kept: () => status('Recovery copy kept on this device. Use Save file to apply edits to the song.'),
      clean: () => status('No unsaved Code edits.'),
      alone: async text => {
        assert.equal(await editor.inputValue(), text);
        assert.equal(await p.getByText('Other recovery copies',{exact:true}).count(), 0);
      }
    };
  };

  const a = await open(), b = await open();
  await a.alone(saved);
  await b.alone(saved);
  const other = saved + '// keep this in the other window\n';
  await b.editor.fill(other);
  await b.kept();
  const request = a.p.waitForRequest(checkpoint);
  await a.editor.focus();
  await a.editor.evaluate(el => el.setSelectionRange(el.value.length, el.value.length));
  await a.p.keyboard.insertText('// temporary edit\n');
  await a.kept();
  const write = await request;
  const csrf = await write.headerValue('x-csrf-token');
  const old = write.postDataJSON();
  assert.equal(old.content, saved + '// temporary edit\n');
  await a.editor.press('ControlOrMeta+z');
  await a.p.close(); // No wait for the next tick or a network acknowledgement.
  const reopened = await open();
  await reopened.alone(other);
  await reopened.p.close();
  const late = await context.request.post(checkpoint, {
    headers:{'X-CSRF-Token':csrf, Accept:'application/json', Origin:new URL(base).origin},
    data:old
  });
  assert.equal(late.status(),409,'a delayed write cannot bring back the closed copy');

  // Returning to disk text and retyping in the same task needs two different IDs.
  let closes = 0;
  await b.p.route(checkpoint, route => {
    if (route.request().postDataJSON().intent === 'clear' && ++closes === 1) {
      return route.fulfill({status:503,body:'temporarily unavailable'});
    }
    return route.continue();
  });
  const retried = b.p.waitForResponse(r => r.url() === checkpoint && r.status() === 200 && r.request().postDataJSON().intent === 'clear');
  const cleared = b.p.waitForRequest(r => r.url() === checkpoint && r.postDataJSON().intent === 'clear');
  const next = b.p.waitForRequest(r => r.url() === checkpoint && !!r.postDataJSON().content);
  await b.editor.evaluate((el,text) => {
    for (const value of [text,text+'// new idea\n']) {
      el.value = value;
      el.dispatchEvent(new Event('input',{bubbles:true}));
    }
  },saved);
  await b.kept();
  const receipt = (await cleared).postDataJSON(), fresh = (await next).postDataJSON();
  assert.deepEqual((await retried).request().postDataJSON(),receipt);
  assert.equal(closes,2,'retyping must not cancel cleanup of the previous copy');
  assert.equal('content' in receipt,false,'only the receipt survives tab close');
  assert.notEqual(receipt.recoveryId,fresh.recoveryId);
  assert.equal(fresh.content,saved+'// new idea\n');
  const latest = await open();
  await latest.alone(fresh.content);
  await latest.p.close();
  await b.editor.fill(saved);
  await b.clean();
  await b.p.close();

  // The old server reply can arrive after the newer closing receipt.
  const c = await open();
  await c.alone(saved);
  let notify:()=>void, release:()=>void;
  const stored = new Promise<void>(resolve => notify=resolve);
  const hold = new Promise<void>(resolve => release=resolve);
  await c.p.route(checkpoint, async route => {
    if (route.request().postDataJSON().intent === 'clear') return route.continue();
    const response = await route.fetch();
    notify();
    await hold;
    await route.fulfill({response});
  });
  const delivered = c.p.waitForResponse(r => r.url() === checkpoint && !!r.request().postDataJSON().content);
  await c.editor.fill(other);
  await stored;
  try {
    await c.editor.fill(saved);
    await c.clean();
  } finally {
    release();
  }
  await (await delivered).finished();
  const final = await open();
  await final.alone(saved);
  await c.clean();
  assert.equal(new URL(c.p.url()).searchParams.has('codeDraft'),false);
  assert.deepEqual(errors,[]);
  // Undo inside a single task, before a checkpoint ever leaves the page,
  // requires neither a network write nor a permanent on-disk receipt.
  const unnecessary:string[] = [];
  final.p.on('request', r => { if (r.url() === checkpoint) unnecessary.push(r.method()); });
  await final.editor.evaluate(el => {
    const original = el.value;
    for (const value of [original+'// scratch', original]) {
      el.value = value;
      el.dispatchEvent(new Event('input',{bubbles:true}));
    }
  });
  await final.clean();
  assert.equal(await final.p.locator('#score [name=recoveryId]').inputValue(),'');
  assert.deepEqual(unnecessary,[]);
  // A file check can be submitted and undone before the first checkpoint.
  // Hold it until the server has already closed that recovery ID.
  let finishCheck:()=>void;
  const checkURL = new URL('/__actions/source',base).href;
  const checking = new Promise<void>(resolve => finishCheck=resolve);
  await final.p.route(checkURL, async route => {
    await checking;
    await route.continue();
  });
  const checked = final.p.waitForResponse(checkURL);
  const closed = final.p.waitForResponse(r => r.url() === checkpoint && r.request().postDataJSON().intent === 'clear');
  try {
    await final.editor.evaluate(el => {
      const saved = el.value;
      el.value = saved + '// hold this check\n';
      el.dispatchEvent(new Event('input',{bubbles:true}));
      el.form.requestSubmit(el.form.querySelector('button[value=check]'));
      el.value = saved;
      el.dispatchEvent(new Event('input',{bubbles:true}));
    });
    assert.equal((await closed).status(),200);
  } finally {
    finishCheck();
  }
  assert.equal((await checked).status(),200);
  await final.clean();
  const afterCheck = await open();
  await afterCheck.alone(saved);
  assert.equal(await afterCheck.p.locator('#score [data-code-unsaved]').count(),0);
  const after = await state();
  assert.equal(after.revision,before.revision);
  assert.equal(after.source,before.source);
});
