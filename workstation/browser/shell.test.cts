/*
 * Studio shell regression. Application behavior remains GoSX; JavaScript in
 * this file only drives and observes the browser.
 *
 * ./build/cicada studio /path/to/disposable.cicada --audio null --listen 127.0.0.1:8190
 * CICADA_STUDIO_URL=http://127.0.0.1:8190 node --test workstation/browser/shell.test.cts
 *
 * Install Playwright in the test environment, or set CICADA_PLAYWRIGHT_MODULE
 * to its package path or a createRequire anchor. CICADA_CHROME_PATH selects an
 * installed Chrome; CICADA_HEADLESS=0 shows it. Several tests change the score:
 * they post a pattern edit, press Undo and may record or resample. Run them only
 * against a disposable score on a fresh Studio process, as CI does, because the
 * first browser session to reach a Studio owns it.
 */
'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {createRequire} = require('node:module');
const test = require('node:test');

function playwright() {
  const location = process.env.CICADA_PLAYWRIGHT_MODULE;
  if (!location) return require('playwright');
  try {
    const loaded = require(path.resolve(location));
    if (loaded.chromium) return loaded;
  } catch (error) {
    if (error.code !== 'MODULE_NOT_FOUND') throw error;
  }
  return createRequire(path.resolve(location))('playwright');
}

let shared;
async function sharedBrowser() {
  if (!shared) {
    let executablePath = process.env.CICADA_CHROME_PATH;
    if (!executablePath && process.platform === 'win32') {
      executablePath = [process.env.PROGRAMFILES, process.env['PROGRAMFILES(X86)']]
        .filter(Boolean).map(root => path.join(root, 'Google', 'Chrome', 'Application', 'chrome.exe')).find(candidate => fs.existsSync(candidate));
    }
    const browser = await playwright().chromium.launch({headless: process.env.CICADA_HEADLESS !== '0', executablePath, args: ['--autoplay-policy=no-user-gesture-required', '--mute-audio']});
    shared = {browser, context: await browser.newContext({viewport: {width: 1440, height: 900}})};
    // A packaged Studio prints a one-use owner URL. Consume it in this test
    // context before opening canonical shell URLs, just as the native host does.
    const startup = new URL(process.env.CICADA_STUDIO_URL);
    if (startup.pathname.startsWith('/__local/')) {
      const page = await shared.context.newPage();
      await page.goto(startup.href);
      await page.close();
    }
  }
  return shared;
}

// Code starts closed for users. These scenarios type into the score, so they
// open it as a stored layout preference would. codeOpen: null stores the
// closed default instead (the harness opens Code for contexts without a
// preference, and init-script order is unspecified); TestShellPanes covers the
// server's no-preference default.
async function openShell(search = '', viewport, platform, {codeOpen = true} = {}) {
  assert.ok(process.env.CICADA_STUDIO_URL, 'set CICADA_STUDIO_URL to a running Studio');
  const base = new URL(process.env.CICADA_STUDIO_URL);
  assert.ok(['127.0.0.1', 'localhost', '[::1]'].includes(base.hostname), 'use a local Studio');
  const {context} = await sharedBrowser();
  const page = await context.newPage();
  await page.addInitScript(open => {
    try {
      // Start each page in the requested layout. Reloads should exercise
      // the preferences Studio actually saved in this tab.
      if (sessionStorage.getItem('cicada:test:shell:seed')) return;
      sessionStorage.setItem('cicada:test:shell:seed','yes');
      // An explicit source link must stay open through the storage and
      // engine mounts, even when the last saved layout had Code closed.
      if (new URL(location.href).searchParams.get('region') === 'code') {
        document.addEventListener('toggle', event => {
          const pane = event.target as HTMLDetailsElement;
          if (pane.matches('#studio-code > details') && !pane.open) {
            sessionStorage.setItem('cicada:test:code-collapsed','yes');
          }
        },true);
      }
      localStorage.setItem('studio:layout:codeOpen', JSON.stringify(open === null ? false : open));
      localStorage.setItem('studio:layout:codeSplit', JSON.stringify(open !== null));
    } catch {}
  }, codeOpen);
  // The server renders the panes from this cookie, as the shell engine writes it.
  await context.addCookies([{name: 'cicada_panes', value: codeOpen === null ? '10' : (codeOpen ? '1111' : '1011'), url: base.origin}]);
  if (platform) await page.addInitScript(value => {
    Object.defineProperty(navigator, 'platform', {get: () => value});
    Object.defineProperty(navigator, 'userAgentData', {get: () => ({platform: value})});
  }, platform);
  page.setDefaultTimeout(15_000);
  if (viewport) await page.setViewportSize(viewport);
  const requests = [], errors = [];
  page.on('request', request => requests.push(`${request.method()} ${new URL(request.url()).pathname}`));
  page.on('pageerror', error => errors.push(error.message));
  const target = new URL('/studio', base);
  target.search = search;
  await page.goto(target.href);
  await page.locator('#studio-shell').waitFor();
  // Commands register in the JS workbench before the Go shell engine mounts.
  // Wait for both before focusing controls or dispatching shell events.
  await page.waitForFunction(() => window.__gosx?.commands?.list?.().length > 0);
  await page.locator('#studio-shell[data-shell-actions="ready"]').waitFor();
  return {page, requests, errors};
}

async function focusWorkspace(page) {
  await page.evaluate(() => document.activeElement?.blur());
  assert.equal(await page.evaluate(() => document.activeElement === document.body), true, 'global shortcuts start outside native controls');
}

const actionPosts = requests => requests.filter(request => request.startsWith('POST /__actions/') && !/^POST \/__actions\/(source|note)-checkpoint$/.test(request));
const actionValues = async request => request.headers()['content-type']?.includes('application/json')
  ? request.postDataJSON() : Object.fromEntries(await new Response(request.postDataBuffer(), {headers: {'Content-Type': request.headers()['content-type']}}).formData());

async function waitUntil(check, message) {
  const deadline = Date.now() + 15_000;
  while (Date.now() < deadline) {
    if (await check()) return;
    await new Promise(resolve => setTimeout(resolve, 50));
  }
  assert.fail(message);
}

test('shell renders every region without a page scrollbar', async () => {
  const {page, errors} = await openShell('', undefined, undefined, {codeOpen: null});
  for (const id of ['studio-browser', 'studio-center', 'studio-detail']) {
    assert.ok(await page.locator(`#${id}`).isVisible(), `${id} is visible`);
  }
  // Code starts closed, giving its width to the song; the top bar opens it.
  assert.equal(await page.locator('#studio-code > details').evaluate(node => node.open), false, 'Code starts closed');
  await page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]').click();
  await page.locator('#studio-code > details[open] textarea').first().waitFor();
  assert.ok(await page.locator('[role="toolbar"][aria-label="Transport"]').isVisible());
  const size = await page.evaluate(() => ({scroll: document.documentElement.scrollHeight, client: document.documentElement.clientHeight}));
  assert.equal(size.scroll, size.client, 'the page never scrolls; regions scroll inside');
  assert.deepEqual(errors, []);
  await page.close();
});

test('Code opens from the native rail before the layout engine mounts', async () => {
  const {browser,context}=await sharedBrowser();
  const origin=new URL(process.env.CICADA_STUDIO_URL!).origin;
  const bare=await browser.newContext({
    javaScriptEnabled:false, storageState:await context.storageState(), viewport:{width:1280,height:800},
  });
  try {
    await bare.addCookies([{name:'cicada_panes',value:'1010',url:origin}]);
    const page=await bare.newPage();
    page.setDefaultTimeout(10_000);
    await page.goto(origin+'/studio');
    const code=page.locator('#studio-code');
    const rail=code.locator(':scope > details > summary');
    const center=page.locator('#studio-center');
    const library=page.locator('#studio-browser > details > summary');
    await center.waitFor();
    assert.equal(await page.locator('#studio-shell').getAttribute('data-code-open'),null);
    assert.equal(Math.round((await code.boundingBox()).width),36);
    await rail.click();
    assert.ok(await code.locator('#editor-content').isVisible());
    assert.equal(await center.isVisible(),false);
    assert.ok((await code.boundingBox()).width>=1278);
    await rail.press('Enter');
    assert.ok(await center.isVisible());
    await library.click();
    assert.equal(Math.round((await page.locator('#studio-browser').boundingBox()).width),36);
    assert.ok(await page.locator('.shell-pane-toggle[data-pane=library][data-pane-action=show]').isVisible());
  } finally {
    await bare.close();
  }
});

test('Code opens across the workbench and keeps one editable buffer when split', async t => {
  const {page, requests, errors} = await openShell('?tab=session', {width:1440,height:900}, undefined, {codeOpen:null});
  const code = page.locator('#studio-code');
  const center = page.locator('#studio-center');
  const field = code.getByRole('textbox',{name:'Cicada score',exact:true});
  const show = page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]');
  const proof = async (name:string) => {
    if (process.env.CICADA_SCORE_EVIDENCE)
      await page.screenshot({path:path.join(process.env.CICADA_SCORE_EVIDENCE,name+'.png')});
  };
  try {
    // Mount the editor, but defer measuring and drawing the gutter until
    // there is space for the text. The rail width is not a wrapping width.
    await page.waitForFunction(()=>document.querySelector('#editor-content')?.closest('form')?.hasAttribute('data-undo-depth'));
    const hidden=await code.evaluate(el=>({
      rows:el.querySelector('#editor-line-numbers')!.childElementCount,
      lines:el.querySelector<HTMLTextAreaElement>('#score textarea')!.value.split('\n').length,
      width:el.querySelector<HTMLTextAreaElement>('#score textarea')!.clientWidth,
    }));
    assert.equal(hidden.width,0,'closed Code still measured the hidden score');
    assert.equal(hidden.rows,0,'closed Code populated the gutter before it was visible');
    const paneState=async (open:boolean,focused:boolean)=>{
      const states=await page.evaluate(()=>{
        const shell=document.getElementById('studio-shell')!, dock=document.getElementById('studio-workbench')!;
        return [shell.dataset.codeOpen,shell.dataset.browserOpen,shell.dataset.scoreFocused,dock.dataset.scoreFocused];
      });
      assert.deepEqual(states,[String(open),'true',String(focused),String(focused)]);
    };
    await paneState(false,false);
    const before=await center.boundingBox();
    const revision=await page.locator('[data-region-revision]').first().getAttribute('data-region-revision');
    await show.click();
    await field.waitFor();
    await paneState(true,true);
    const editor=await field.elementHandle();
    const source=await field.inputValue();
    await page.waitForFunction(()=>document.querySelector('#editor-line-numbers span'));
    const numbers=await code.locator('#editor-line-numbers span:not(.editor-line-continuation)').allTextContents();
    assert.deepEqual(numbers,Array.from({length:hidden.lines},(_,i)=>String(i+1)));
    // Watch two recording polls, including the intervening transport polls.
    // Hidden mixer widgets must not force a layout every 250 ms.
    const meterReads=await page.evaluateHandle(()=>{
      const mixer=document.getElementById('view-panel-mixer')!;
      const rects=mixer.getClientRects, query=document.querySelectorAll;
      const reads:string[]=[];
      mixer.getClientRects=function(){reads.push('mixer');return rects.call(this);};
      document.querySelectorAll=function(selector:string){
        if(selector.includes('data-eq-spectrum')) reads.push('eq');
        return query.call(this,selector);
      } as typeof query;
      return ()=>{mixer.getClientRects=rects;document.querySelectorAll=query;return reads;};
    });
    const launch=page.locator('[data-live-launch-status]').first();
    await page.waitForFunction(()=>document.querySelector('[data-live-launch-status]')?.textContent==='Transport stopped.');
    const observer=await launch.evaluateHandle(label=>{
      const changed:string[]=[];
      const observer=new MutationObserver(records=>changed.push(...records.map(r=>(r.target as Element).outerHTML.slice(0,120))));
      observer.observe(label,{childList:true});
      for(const button of document.querySelectorAll('[data-automation-record-command]')) observer.observe(button,{childList:true});
      return {observer,changed};
    });
    const idle=requests.length;
    await waitUntil(()=>requests.slice(idle).filter(x=>x==='GET /api/capture').length>=2 &&
      requests.slice(idle).filter(x=>x==='GET /api/transport').length>=2,'idle Code kept receiving device and live transport state');
    const changes=await observer.evaluate(({observer,changed})=>{observer.disconnect();return changed;});
    await observer.dispose();
    const hiddenReads=await meterReads.evaluate(finish=>finish());
    await meterReads.dispose();
    assert.deepEqual(hiddenReads,[],'Code inspected hidden mixer controls');
    assert.deepEqual(changes,[],'idle playback rewrote controls while editing Code');
    const navCount=requests.filter(x=>x==='GET /studio').length;
    for(const [width,height] of [[1440,900],[1024,700],[800,640]]) {
      await page.setViewportSize({width,height});
      await center.waitFor({state:'hidden'});
      await page.waitForFunction(()=>{
        const first=document.querySelector('#editor-line-numbers span');
        // The fixture starts with two short lines. After reflow, both
        // should occupy exactly one visual row.
        return first && first.nextElementSibling?.textContent==='2';
      });
      await proof('score-'+width);
      const size=await field.evaluate((el:HTMLTextAreaElement)=>{
        const css=getComputedStyle(el), rect=el.getBoundingClientRect();
        return {usable:el.clientWidth-parseFloat(css.paddingLeft)-parseFloat(css.paddingRight),
          width:rect.width,height:rect.height,rows:Math.floor(rect.height/parseFloat(css.lineHeight))};
      });
      t.diagnostic('Code at '+width+' px '+JSON.stringify(size));
      assert.ok(size.usable>=width-112 && size.height>=height*.55,'editor did not fill the workspace');
      assert.ok((await code.boundingBox()).width>=width-2,'Code constrained by old sidebar dimensions');
      assert.ok(await page.locator('[role="toolbar"][aria-label="Transport"]').isVisible());
      assert.ok(await code.getByRole('button',{name:'Save file'}).isVisible());
      assert.ok(await code.getByRole('button',{name:'Check file'}).isVisible());
      assert.equal(await code.getByRole('separator').count(),0);
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    }
    await page.setViewportSize({width:1440,height:900});
    const draft=source+'// working draft '+('long line '.repeat(15))+'\n';
    await field.focus();
    await field.evaluate((node:HTMLTextAreaElement)=>node.setSelectionRange(node.value.length,node.value.length));
    await page.keyboard.insertText(draft.slice(source.length));
    assert.equal(await field.inputValue(),draft);
    assert.equal(await page.locator('#studio-shell > .skip').getAttribute('href'),'#score');
    await field.evaluate((node:HTMLTextAreaElement)=>node.setSelectionRange(2,7));
    await code.getByRole('button',{name:'Split view'}).click();
    await center.waitFor();
    await paneState(true,false);
    await proof('score-split');
    assert.ok((await code.boundingBox()).width<800);
    assert.ok(await code.getByRole('separator',{name:'Resize Code lens'}).isVisible());
    await code.getByRole('button',{name:'Full width'}).click();
    await center.waitFor({state:'hidden'});
    assert.deepEqual(await field.evaluate((node:HTMLTextAreaElement)=>[node.selectionStart,node.selectionEnd]),[2,7]);
    await code.locator('summary').first().press('Enter');
    await center.waitFor();
    await paneState(false,false);
    assert.deepEqual(await center.boundingBox(),before);
    assert.ok(await page.locator('#view-tab-session[aria-current="page"]').isVisible());
    await show.click();
    await field.waitFor();
    assert.equal(await editor.evaluate(node=>node===document.querySelector('#score textarea')),true,'score node was replaced');
    assert.equal(await field.inputValue(),draft);
    assert.equal(await page.locator('[data-region-revision]').first().getAttribute('data-region-revision'),revision);
    assert.equal(requests.filter(x=>x==='GET /studio').length,navCount,'layout switch navigated');
    await field.press('ControlOrMeta+z');
    assert.equal(await field.inputValue(),source,'native text undo must survive layout switches');
    assert.deepEqual(actionPosts(requests),[],'text undo must not undo a song revision');
    await code.locator('summary').first().click();
    await center.waitFor();
    assert.equal(await page.locator('#studio-shell > .skip').getAttribute('href'),'#studio-center');
    await page.locator('[data-desktop-layouts] > summary').click();
    await page.locator('[data-layout-id=code]').click();
    await field.waitFor();
    await center.waitFor({state:'hidden'});
    assert.ok((await field.boundingBox()).width>=1438,'Code layout constrained the score');
    await code.locator('summary').first().click();
    await page.locator('#view-tab-session[aria-current="page"]').waitFor();
    assert.deepEqual(await center.boundingBox(),before,'Code preset changed song layout');
    await page.keyboard.press('ControlOrMeta+Alt+Digit4');
    await field.waitFor();
    await focusWorkspace(page);
    await page.keyboard.press('Alt+Shift+Digit3');
    await page.locator('#view-tab-mixer[aria-current="page"]').waitFor();
    assert.ok(await field.isHidden(),'Mixer shortcut stayed behind the editor');
    await show.click();
    await field.waitFor();
    await focusWorkspace(page);
    await page.keyboard.press('Alt+Shift+Digit5');
    await page.locator('#detail-tab-device[aria-current="page"]').waitFor();
    assert.ok(await field.isHidden(),'Device shortcut stayed behind the editor');
    await page.setViewportSize({width:390,height:844});
    await page.locator('.shell-phone-nav [data-shell-region=code]').click();
    await field.waitFor();
    await proof('score-390');
    assert.ok((await code.boundingBox()).width>=389);
    assert.ok(await code.getByRole('button',{name:'Split view'}).isHidden());
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    assert.deepEqual(errors,[]);
  } finally {
    await page.close();
  }
});

test('Code opens at the same caret through reflow, view changes and the phone breakpoint', {timeout:60_000}, async () => {
  const {page,errors,requests}=await openShell('', {width:1440,height:900}, undefined, {codeOpen:null});
  const code=page.locator('#studio-code');
  const field=code.getByRole('textbox',{name:'Cicada score',exact:true});
  const skip=page.locator('#studio-shell > .skip');
  const ready=()=>page.locator('#studio-shell[data-shell-actions="ready"]').waitFor();
  const split=()=>code.getByRole('button',{name:'Split view',exact:true}).click();
  const expand=()=>code.getByRole('button',{name:'Full width',exact:true}).click();
  try {
    await page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]').click();
    await page.waitForFunction(()=>document.activeElement===document.querySelector('#score textarea'));
    const source=await field.inputValue();
    const lines=Array.from({length:105},(_,i)=>'// '+i+' '+('long row '.repeat(i===61?240:20)));
    lines[61]='// 🌙 '+lines[61];
    const prefix=lines.slice(0,61).join('\n')+'\n';
    const column=1801;
    const offset=prefix.length+Array.from(lines[61]).slice(0,column-1).join('').length;
    const draft=lines.join('\n')+'\n'+source;
    await field.evaluate((node:HTMLTextAreaElement)=>node.setSelectionRange(0,0));
    await page.keyboard.insertText(draft.slice(0,draft.length-source.length));
    await code.getByRole('button',{name:'Go to line',exact:true}).click();
    const jump=code.getByRole('textbox',{name:'Line and column',exact:true});
    await jump.fill('62:'+column);
    await jump.press('Enter');
    const atCaret=async()=>{
      // Check the actual painted character, independently of how the
      // editor finds it. Logical line 62 can fill several viewports.
      await page.waitForFunction(offset=>{
        const field=document.querySelector<HTMLTextAreaElement>('#score textarea');
        const text=document.querySelector('#editor-highlight-content');
        if (!field || !text || field.selectionStart!==offset || field.selectionEnd!==offset) return false;
        const bounds=field.getBoundingClientRect();
        if (bounds.height<=0) return false;
        const walker=document.createTreeWalker(text,NodeFilter.SHOW_TEXT);
        for (let node=walker.nextNode();node;node=walker.nextNode()) {
          const units=node.textContent!.length;
          if (offset>=units) { offset-=units; continue; }
          const range=document.createRange();
          range.setStart(node,offset);range.setEnd(node,offset+1);
          const rect=range.getBoundingClientRect();
          return rect.height>0 && rect.top>=bounds.top && rect.bottom<=bounds.bottom &&
            Math.abs(field.scrollTop-document.querySelector('#editor-line-numbers')!.scrollTop)<=1;
        }
        return false;
      },offset);
      assert.equal(await field.inputValue(),draft);
    };
    await atCaret();
    await split();
    await page.locator('#studio-center').waitFor();
    await atCaret();
    await expand();
    await page.locator('#studio-center').waitFor({state:'hidden'});
    await atCaret();
    for(const [width,height] of [[800,640],[390,844],[1440,900]]) {
      await page.setViewportSize({width,height});
      await atCaret();
      assert.equal(await skip.getAttribute('href'),'#score');
    }
    await field.press('ControlOrMeta+Alt+Digit4');
    await page.locator('#studio-center').waitFor();
    assert.ok(await field.isHidden());
    await page.keyboard.press('ControlOrMeta+Alt+Digit4');
    await field.waitFor();
    await atCaret();
    await field.press('ControlOrMeta+z');
    assert.equal(await field.inputValue(),source,'a layout switch broke native Undo');
    assert.deepEqual(actionPosts(requests),[],'reflow wrote the score');
    await split();
    await page.waitForFunction(()=>localStorage.getItem('studio:layout:codeSplit')==='true');
    await page.reload();await ready();await field.waitFor();
    await page.locator('#studio-center').waitFor();
    assert.ok((await code.boundingBox()).width<800);
    await page.setViewportSize({width:390,height:844});
    await page.locator('.shell-phone-nav [data-shell-region=code]').click();
    await page.locator('.skip[href="#score"]').waitFor({state:'attached'});
    await field.waitFor();
    await page.locator('.shell-phone-nav [data-shell-region=detail]').click();
    await page.locator('.skip[href="#studio-detail"]').waitFor({state:'attached'});
    await page.locator('#studio-detail').waitFor();
    await page.setViewportSize({width:1440,height:900});
    await expand();
    await page.waitForFunction(()=>localStorage.getItem('studio:layout:codeSplit')==='false');
    await page.reload();await ready();await field.waitFor();
    assert.ok((await code.boundingBox()).width>=1438);
    assert.deepEqual(errors,[]);
  } finally {
    await page.close();
  }
});

test('Code opens native text for a large edit and restores aligned colors after a failed analysis', {timeout:60_000}, async () => {
  const {page,errors,requests}=await openShell('?region=code',{width:1280,height:800},undefined,{codeOpen:null});
  const field=page.locator('#score textarea');
  const overlay=page.locator('#score .editor-highlight-layer');
  try {
    await page.waitForFunction(()=>document.querySelector<HTMLTextAreaElement>('#editor-content')?.form?.dataset.codeIntelligenceLane==='server');
    await page.locator('#editor-highlight-content span').first().waitFor();
    const saved=await field.inputValue();
    const lastPaint=await overlay.textContent();
    await page.route('**/__code/analysis*', route=>route.fulfill({status:503,body:'Retry'}), {times:1});
    const added='\n'+'// 🎛 input\n'.repeat(1600)+'// pending';
    await field.focus();
    await field.evaluate((node:HTMLTextAreaElement)=>node.setSelectionRange(node.value.length,node.value.length));
    await page.keyboard.insertText(added);
    const retry=page.getByRole('button',{name:'Retry colors'});
    await retry.waitFor();
    assert.ok(await overlay.isHidden());
    assert.equal(await overlay.textContent(),lastPaint,'pending edits rewrote the hidden document');
    assert.equal(await field.inputValue(),saved+added);
    const ink=await field.evaluate((node:HTMLTextAreaElement)=>{
      const style=getComputedStyle(node);
      return [style.color,style.webkitTextFillColor];
    });
    for(const color of ink) assert.notEqual(color,'rgba(0, 0, 0, 0)','analysis failure made the edit invisible');
    await retry.click();
    await page.waitForFunction(()=>{
      const text=document.querySelector<HTMLTextAreaElement>('#editor-content')!;
      const layer=document.querySelector<HTMLElement>('#score .editor-highlight-layer')!;
      return !layer.hidden && text.scrollTop>0 && Math.abs(layer.scrollTop-text.scrollTop)<1 &&
        layer.textContent===text.value+'\n' && Array.from(layer.querySelectorAll('.syntax-comment')).some(n=>n.textContent?.endsWith('pending'));
    });
    assert.equal(await field.inputValue(),saved+added);
    assert.ok(await retry.isHidden());
    assert.ok(await field.evaluate(node=>document.activeElement===node));
    // This suite shares one Studio session. Clear the checkpoint before
    // later tests exercise refresh and their own recovery copies.
    await field.fill(saved);
    await page.getByText('No unsaved Code edits.',{exact:true}).waitFor();
    assert.deepEqual(actionPosts(requests),[]);
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('Code opens a large Unicode score and colors the visible rows without reanalyzing on scroll', {timeout:60_000}, async t => {
  const {page,errors,requests}=await openShell('', {width:1440,height:900}, undefined, {codeOpen:null});
  const field=page.locator('#score textarea');
  const code=page.locator('#studio-code');
  try {
    await page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]').click();
    await field.waitFor();
    const saved=await field.inputValue();
    const prefix=Array.from({length:800},(_,i)=>'pattern grid'+i+' { 1 . 5 . } // 🎧 café row-'+i+'-end').join('\n')+'\n';
    await field.focus();
    await field.evaluate((node:HTMLTextAreaElement)=>node.setSelectionRange(0,0));
    await page.keyboard.insertText(prefix);
    const check=async(row:number)=>{
      await page.waitForFunction(row=>{
        const layer=document.querySelector<HTMLElement>('#editor-highlight-content')!;
        const value=document.querySelector<HTMLTextAreaElement>('#score textarea')!.value;
        return layer.textContent===value+'\n' &&
          Array.from(layer.querySelectorAll('.syntax-comment')).some(n=>n.textContent.includes('🎧 café row-'+row+'-end'));
      },row);
      const count=await page.locator('#editor-highlight-content span').count();
      assert.ok(count>0 && count<1600,'unexpected number of colored tokens '+count);
      assert.equal(await field.inputValue(),prefix+saved);
      return count;
    };
    await field.evaluate((node:HTMLTextAreaElement)=>{node.scrollTop=0});
    const first=await check(0);
    const reads=()=>requests.filter(name=>name==='POST /__code/analysis').length;
    const before=reads();
    assert.ok(before>0);
    const goto=async(line:number)=>{
      await code.getByRole('button',{name:'Go to line',exact:true}).click();
      const jump=code.getByRole('textbox',{name:'Line and column',exact:true});
      await jump.fill(String(line));
      await jump.press('Enter');
    };
    await goto(410);
    const middle=await check(409);
    await code.getByRole('button',{name:'Split view',exact:true}).click();
    await page.locator('#studio-center').waitFor();
    await goto(796);
    const end=await check(795);
    assert.equal(reads(),before,'viewport changes reparsed the score');
    assert.deepEqual(actionPosts(requests),[]);
    await field.press('ControlOrMeta+z');
    assert.equal(await field.inputValue(),saved,'painting the score lost text Undo');
    assert.deepEqual(errors,[]);
    t.diagnostic('Syntax spans at start, middle and end '+[first,middle,end].join(', '));

    // A single wrapped line must also be bounded. The seventh degree is
    // deliberately unique so we can check its actual paint position.
    const left='pattern wrapped { '+('1 . '.repeat(2400));
    const giant=left+'7 . '+('1 . '.repeat(2400))+'}\n';
    await field.evaluate((node:HTMLTextAreaElement)=>node.setSelectionRange(0,0));
    await page.keyboard.insertText(giant);
    await code.getByRole('button',{name:'Go to line',exact:true}).click();
    const jump=code.getByRole('textbox',{name:'Line and column',exact:true});
    await jump.fill('1:'+(left.length+1));
    await jump.press('Enter');
    await page.waitForFunction(offset=>{
      const source=document.querySelector<HTMLTextAreaElement>('#score textarea')!;
      const layer=document.querySelector<HTMLElement>('#editor-highlight-content')!;
      const bounds=source.getBoundingClientRect();
      return source.selectionStart===offset && layer.textContent===source.value+'\n' &&
        Array.from(layer.querySelectorAll('.syntax-constant-pitch-degree')).some(el=>{
          if(el.textContent!=='7') return false;
          const pos=el.getBoundingClientRect();
          return pos.top>=bounds.top && pos.bottom<=bounds.bottom+1;
        });
    },left.length);
    const wrapped=await page.locator('#editor-highlight-content span').count();
    assert.ok(wrapped<2100,'colored a whole long line: '+wrapped);
    t.diagnostic('Syntax spans in a wrapped line '+wrapped);
    await field.press('ControlOrMeta+z');
    assert.equal(await field.inputValue(),saved);
    assert.deepEqual(actionPosts(requests),[]);
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('Code opens the exact clip step after a blank line with indentation', async () => {
  const {page,errors}=await openShell('?region=code&pattern=continuity&codePattern=continuity&step=1', {width:1280,height:800},undefined,{codeOpen:null});
  try {
    const editor=page.locator('#editor-content');
    await page.waitForFunction(()=>{
      const node=document.querySelector<HTMLTextAreaElement>('#editor-content');
      return node && node.selectionEnd>node.selectionStart;
    });
    const cursor=await editor.evaluate((node:HTMLTextAreaElement)=>({
      start:node.selectionStart, token:node.value.slice(node.selectionStart,node.selectionEnd),
      expected:node.value.indexOf('1 . .',node.value.indexOf('pattern continuity')),
    }));
    assert.ok(cursor.expected>0,'the continuity fixture lost its first note');
    assert.deepEqual([cursor.start,cursor.token],[cursor.expected,'1']);
    assert.deepEqual(errors,[]);
  } finally {await page.close();}
});

test('Code protects a whitespace-only edit from saved clip links and refresh', async () => {
  const {page,errors,requests}=await openShell('?region=code&pattern=continuity',{width:1280,height:800},undefined,{codeOpen:null});
  const editor=page.locator('#editor-content');
  const source=await editor.inputValue();
  try {
    const edited=source.replace('\n  \n','\n\n');
    assert.notEqual(edited,source,'fixture needs an indentation-only line');
    await editor.fill(edited);
    const link=page.locator('#score [data-code-show-clip]');
    await editor.evaluate((node:HTMLTextAreaElement)=>{
      const at=node.value.indexOf('1 . .',node.value.indexOf('pattern continuity'));
      node.setSelectionRange(at,at+1);
    });
    // A saved range is unsafe as soon as even a single space moves.
    const cancelled=await link.evaluate(node=>!node.dispatchEvent(new MouseEvent('click',{bubbles:true,cancelable:true})));
    assert.ok(cancelled);
    await page.getByText('Save Code before opening a clip from the edited text.',{exact:true}).first().waitFor({state:'attached'});
    await page.evaluate(()=>document.dispatchEvent(new Event('cicada:shell-refresh')));
    await page.locator('#studio-refresh-notice').waitFor({state:'visible'});
    assert.equal(await editor.inputValue(),edited);
    assert.deepEqual(actionPosts(requests),[]);
    assert.deepEqual(errors,[]);
  } finally {
    if(await editor.isVisible()){
      await editor.fill(source);
      await page.getByText('No unsaved Code edits.',{exact:true}).waitFor();
    }
    await page.close();
  }
});

test('Code opens from a source link and Back to song clears the reveal on reload', async () => {
  const {page,errors}=await openShell('?tab=mixer&region=code', {width:1280,height:800}, undefined, {codeOpen:null});
  try {
    const field=page.locator('#score textarea').first();
    await field.waitFor();
    assert.equal(await page.evaluate(()=>sessionStorage.getItem('cicada:test:code-collapsed')),null);
    await page.locator('#studio-code > details > summary').click();
    await page.locator('#view-tab-mixer[aria-current="page"]').waitFor();
    assert.equal(new URL(page.url()).searchParams.has('region'),false);
    await page.reload();
    await page.locator('#studio-shell[data-shell-actions="ready"]').waitFor();
    assert.ok(await field.isHidden());
    assert.ok(await page.locator('#view-tab-mixer[aria-current="page"]').isVisible());
    assert.deepEqual(errors,[]);
  } finally {
    await page.close();
  }
});

test('shell keyboard: a reserved chord does nothing and retired commands are live', {timeout: 45_000}, async () => {
  const {page, requests} = await openShell();
  const chord = await page.evaluate(() => window.__gosx.commands.platformMod() === 'meta' ? 'Meta+e' : 'Control+e');
  try {
    const before = requests.length;
    await page.keyboard.press('Alt+Shift+Digit2');
    await waitUntil(() => page.evaluate(() => window.__gosx?.commands?.available?.('edit.split') === false), 'Session view leaves edit.split unavailable');
    // Install the observer before sending either chord. Code owns shortcuts
    // while it has focus; body.focus() alone does not blur a native textarea.
    await page.evaluate(() => {
      window.__reservedChord = {unavailable: [], keys: []};
      document.addEventListener('gosx:command:unavailable', event => window.__reservedChord.unavailable.push(event.detail.id));
      document.addEventListener('keydown', event => window.__reservedChord.keys.push({
        key: event.key, code: event.code, ctrl: event.ctrlKey, meta: event.metaKey,
        prevented: event.defaultPrevented, target: event.target?.id || event.target?.tagName,
      }));
    });
    if (!(await page.locator('#studio-code > details').evaluate(node => node.open))) await page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]').click();
    const editor = page.locator('#studio-code textarea').first();
    await editor.focus();
    await page.keyboard.press(chord);
    assert.deepEqual(await page.evaluate(() => window.__reservedChord.unavailable), [], 'the editor retains its shortcut ownership');
    assert.equal(await editor.evaluate(node => document.activeElement === node), true, 'the guarded chord retains editor focus');
    assert.deepEqual(actionPosts(requests.slice(before)), [], 'a chord in the editor submits no shell action');
    await page.evaluate(() => document.activeElement?.blur());
    assert.equal(await page.evaluate(() => document.activeElement === document.body), true, 'the global shortcut starts with body focus');
    await page.keyboard.press(chord);
    try {
      await page.waitForFunction(() => window.__reservedChord.unavailable.length > 0, null, {timeout: 15_000});
    } catch (error) {
      const diagnostic = await page.evaluate(() => {
        const commands = window.__gosx?.commands;
        const active = document.activeElement;
        return {
          active: {tag: active?.tagName, id: active?.id, editable: active?.isContentEditable},
          registered: commands?.list?.().some(command => command.id === 'edit.split.elsewhere'),
          available: commands?.available?.('edit.split.elsewhere'),
          shell: document.querySelector('#studio-shell')?.getAttribute('data-shell-actions'),
          observed: window.__reservedChord,
        };
      });
      assert.fail('reserved '+chord+' did not report its unavailable command: ' + JSON.stringify(diagnostic) + '; ' + error.message);
    }
    assert.deepEqual(await page.evaluate(() => window.__reservedChord.unavailable), ['edit.split.elsewhere']);
    assert.deepEqual(actionPosts(requests.slice(before)), [], 'a reserved chord submits no action');
    // The Shortcuts button opens the same disclosure the palette chord does.
    await page.locator('button[data-gosx-disclosure-target="#palette"]').click();
    const dialog = page.locator('#palette');
    await dialog.waitFor({state: 'visible'});
    for (const label of ['Consolidate', 'Group', 'Resume from marker', 'Rename selection']) {
      const row = dialog.locator('li', {hasText: label});
      assert.doesNotMatch(await row.innerText(), /Unavailable/);
    }
    await page.keyboard.press('Escape');
    await dialog.waitFor({state: 'hidden'});
    // Browsers report ? as key "?" or, with Shift held, as "/"; both chords are registered.
    await page.keyboard.press('Shift+/');
    await dialog.waitFor({state: 'visible'});
    await page.keyboard.press('Escape');
    await dialog.waitFor({state: 'hidden'});
  } finally {
    await page.close();
  }
});

test('shell fits a 390 px phone without horizontal scroll and shows one region', async () => {
  const {page} = await openShell('', {width: 390, height: 800});
  assert.ok(await page.locator('#studio-center').isVisible());
  for (const id of ['studio-browser', 'studio-detail', 'studio-code']) {
    assert.ok(!(await page.locator(`#${id}`).isVisible()), `${id} is hidden until chosen`);
  }
  const width = await page.evaluate(() => ({scroll: document.documentElement.scrollWidth, client: document.documentElement.clientWidth}));
  assert.ok(width.scroll <= width.client, 'no horizontal scroll');
  await page.locator('.shell-phone-nav a', {hasText: 'Library'}).click();
  await page.locator('#studio-browser').waitFor({state: 'visible'});
  assert.ok(!(await page.locator('#studio-center').isVisible()));
  await page.close();
});

test('factory sound previews own their keys and keep the Browser scrollable', {timeout: 60_000}, async () => {
  for (const [name, viewport] of [['desktop', {width:1440, height:900}], ['phone', {width:390, height:800}]]) {
    const {page, errors} = await openShell(name === 'phone' ? 'region=browser' : '', viewport);
    try {
      const sounds = page.locator('#cicada-sounds[data-sounds-ready=true]');
      await sounds.waitFor();
      const listen = sounds.locator('[data-sound-preview="warm-pad"]');
      for (const key of ['Enter', 'Space']) {
        await listen.press(key);
        await page.waitForFunction(() => document.querySelector('[data-sound-preview="warm-pad"]').textContent === 'Stop');
        const transport = await (await page.request.get(new URL('/api/transport', process.env.CICADA_STUDIO_URL).href)).json();
        assert.equal(transport.playing, false, key + ' previews without starting the song');
        if (key === 'Space' && process.env.CICADA_SHELL_PROOF_DIR) {
          await fs.promises.mkdir(process.env.CICADA_SHELL_PROOF_DIR, {recursive:true});
          await page.screenshot({path:path.join(process.env.CICADA_SHELL_PROOF_DIR, name + '-listening.png')});
        }
        if (key === 'Space') {
          await sounds.getByLabel('Sound family').selectOption('Keys');
          await sounds.getByLabel('Sound family').selectOption('');
        } else {
          await listen.press('Escape');
        }
        await page.waitForFunction(() => document.querySelector('[data-sound-preview="warm-pad"]').getAttribute('aria-pressed') === 'false');
      }
      await sounds.locator('[data-instrument-patch="soft-bell"]').click();
      const last = sounds.locator('[data-sound-preview="soft-bell"]');
      await last.focus();
      await page.evaluate(() => new Promise(requestAnimationFrame));
      const bounds = await page.evaluate(() => {
        const sidebar = document.querySelector('#studio-browser');
        const scroller = sidebar.querySelector('.shell-scroll');
        const button = sidebar.querySelector('[data-sound-preview="soft-bell"]');
        const s = scroller.getBoundingClientRect(), b = button.getBoundingClientRect();
        return {outerScroll:sidebar.scrollTop, innerScroll:scroller.scrollTop, canScroll:scroller.scrollHeight > scroller.clientHeight,
          buttonVisible:b.top >= s.top && b.bottom <= s.bottom, overflow:document.documentElement.scrollWidth > innerWidth};
      });
      // Compact sound rows may all fit; when they do not, focus scrolls the list.
      assert.ok(bounds.buttonVisible && (bounds.innerScroll > 0 || !bounds.canScroll || bounds.buttonVisible), JSON.stringify(bounds));
      assert.equal(bounds.outerScroll, 0, 'focus scrolls the sound list and preserves the Browser header');
      assert.equal(bounds.overflow, false, 'sounds fit the viewport');
      await page.locator('#library-tab-sounds').scrollIntoViewIfNeeded();
      if (process.env.CICADA_SHELL_PROOF_DIR) {
        await fs.promises.mkdir(process.env.CICADA_SHELL_PROOF_DIR, {recursive:true});
        await page.screenshot({path:path.join(process.env.CICADA_SHELL_PROOF_DIR, name + '.png')});
      }
      assert.deepEqual(errors, []);
    } finally { await page.close(); }
  }
});

test('Tab and Shift+Tab move keyboard focus and never switch views', async () => {
  const {page} = await openShell();
  const commands = [];
  await page.exposeFunction('recordCommand', id => commands.push(id));
  await page.evaluate(() => document.addEventListener('gosx:command', event => window.recordCommand(event.detail.id)));
  await focusWorkspace(page);
  const seen = new Set();
  for (let step = 0; step < 6; step++) {
    await page.keyboard.press('Tab');
    seen.add(await page.evaluate(() => document.activeElement?.id || document.activeElement?.tagName));
  }
  assert.ok(seen.size > 1, 'Tab walks through different elements');
  await page.keyboard.press('Shift+Tab');
  assert.deepEqual(commands, [], 'Tab and Shift+Tab run no command');
  await page.locator('#view-tab-arrange[aria-current="page"]').waitFor();
  await page.close();
});

test('tab lists expose roles, states and labels (axe-style structure check)', async () => {
  const {page} = await openShell('?tab=session');
  const problems = await page.evaluate(() => {
    const found = [];
    for (const list of document.querySelectorAll('[role="tablist"]')) {
      if (!list.getAttribute('aria-label')) found.push('tablist without a label');
      const tabs = [...list.querySelectorAll('[role="tab"]')];
      if (tabs.length < 2) found.push('tablist with fewer than two tabs');
      if (tabs.filter(tab => tab.getAttribute('aria-selected') === 'true').length !== 1) found.push('want exactly one selected tab');
      // The chunk gives exactly one tab stop; the server markup gives none or all.
      const stops = tabs.filter(tab => tab.tabIndex === 0).length;
      if (stops !== 1 && stops !== tabs.length) found.push(`tab stops: ${stops}`);
      for (const tab of tabs) {
        const panel = document.getElementById(tab.getAttribute('aria-controls'));
        if (!panel || panel.getAttribute('role') !== 'tabpanel' || panel.getAttribute('aria-labelledby') !== tab.id) found.push(`tab ${tab.id} has no matching tabpanel`);
        else if (panel.hidden === (tab.getAttribute('aria-selected') === 'true')) found.push(`panel for ${tab.id} hidden state disagrees`);
        if (!tab.textContent.trim()) found.push(`tab ${tab.id} has no name`);
      }
    }
    for (const control of document.querySelectorAll('button, [role="separator"]')) {
      if (!(control.textContent.trim() || control.getAttribute('aria-label'))) found.push(`unnamed ${control.tagName} ${control.className}`);
    }
    return found;
  });
  assert.deepEqual(problems, []);
  await page.close();
});

// Engines that save (sampler resample, Live note takes, finished takes) bump a
// signal, and on /studio one watcher refreshes the shell in place. This test makes the
// change behind the page's back and asks for that refresh, and
// checks what the refresh guarantees: every revision field matches the saved score,
// the shell is still the page that was here, and the next edit is not rejected as stale.
test('shell-region refreshes apply behind-the-back edits without reloading the document', async () => {
  const {page} = await openShell('?tab=arrange');
  const base = new URL(process.env.CICADA_STUDIO_URL as string);
  const {context} = await sharedBrowser();
  const pageErrors: string[] = [];
  page.on('pageerror', error => pageErrors.push(String(error)));
  const state = async () => (await context.request.get(new URL('/api/state', base).href)).json();
  const csrf = await page.locator('input[name="csrf_token"]').first().inputValue();
  await page.evaluate(() => { (window as unknown as {__alive?: boolean}).__alive = true; });
  const editRevisions: string[] = [];
  const edits = [
    '\n// shell refresh fixture one\n',
    '\n// shell refresh fixture two\n',
  ];
  for (const suffix of edits) {
    const before = await state();
    const regions = page.waitForResponse(response =>
      response.request().method() === 'GET' && new URL(response.url()).pathname === '/__studio/regions');
    const edit = await context.request.post(new URL('/__actions/source', base).href, {
      form: {
        csrf_token: csrf,
        generation: before.generation,
        source_revision: before.source_revision,
        revision: before.revision,
        content: before.source + suffix,
        __gosx_return_to: '/studio',
      },
      maxRedirects: 0,
    });
    assert.ok(edit.status() < 400, `the behind-the-back edit must save, got ${edit.status()}`);
    await page.evaluate(() => document.dispatchEvent(new Event('cicada:shell-refresh')));
    const regionsResponse = await regions;
    assert.ok(regionsResponse.status() < 400, `the regions refresh must succeed, got ${regionsResponse.status()}`);
    const after = await state();
    assert.notEqual(after.revision, before.revision, 'the edit advanced the score revision');
    editRevisions.push(after.revision);
    await page.waitForFunction(
      revision => (document.querySelector('#undo-form input[name="revision"]') as HTMLInputElement | null)?.value === revision,
      after.revision,
    );
    assert.equal(await page.locator('#undo-form input[name="revision"]').inputValue(), after.revision);
  }
  await page.locator('#undo-form button[type="submit"]').click();
  await page.waitForFunction(
    revision => (document.querySelector('#undo-form input[name="revision"]') as HTMLInputElement | null)?.value === revision,
    editRevisions[0],
  );
  assert.equal(await page.locator('#undo-form input[name="revision"]').inputValue(), editRevisions[0]);
  assert.equal(await page.evaluate(() => (window as unknown as {__alive?: boolean}).__alive === true), true, 'the document was not reloaded');
  assert.deepEqual(pageErrors, [], 'no page errors during the in-place refreshes');
  await page.close();
});

test('a refresh request keeps unsaved Code lens text and shows a notice', async () => {
  const {page, requests} = await openShell('?tab=arrange');
  if (!(await page.locator('#studio-code > details').evaluate(node => node.open))) await page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]').click();
  const editor = page.locator('#studio-code textarea').first();
  const original = await editor.inputValue();
  await editor.focus();
  await page.keyboard.type(' // unsaved note');
  await page.evaluate(() => { window.__alive = true; });
  const documents = requests.filter(request => request === 'GET /studio').length;
  await page.evaluate(() => document.dispatchEvent(new Event('cicada:shell-refresh')));
  await page.locator('#studio-refresh-notice').waitFor({state: 'visible'});
  assert.equal(await page.evaluate(() => window.__alive === true), true, 'the page was not reloaded');
  assert.match(await editor.inputValue(), /\/\/ unsaved note/, 'the typed text survived');
  assert.equal(requests.filter(request => request === 'GET /studio').length, documents, 'no new shell request');
  assert.ok(await page.locator('#studio-refresh-notice a[href^="/studio"]').count() > 0, 'the notice links to the current page');
  await editor.fill(original);
  await page.getByText('No unsaved Code edits.', {exact: true}).waitFor();
  await page.locator('#studio-refresh-notice').waitFor({state:'hidden'});
  assert.equal(await page.evaluate(() => window.__alive), true);
  await page.close();
});

// Engines ask for a shell refresh through a signal; "cicada:shell-refresh" on the
// document is the same request. A refresh fetches the current regions in place:
// it never discards unsaved work, never reloads the document, and keeps typed
// Code lens text in a clean page while showing a notice if work is unsaved.
test('changing a select and changing it back is clean', async () => {
  const {page, requests, errors} = await openShell('?tab=session');
  await page.locator('[data-live-midi-setup] summary').click();
  const select = page.locator('[data-live-target]');
  const values = await select.locator('option').evaluateAll(options => options.map(option => option.value));
  assert.ok(values.length >= 2, 'the learn-target select has options to change between');
  const original = await select.inputValue();
  await select.focus(); // a person focuses a control before changing it
  const other = values.find(value => value !== original);
  await select.selectOption(other);
  await select.selectOption(original);
  await page.evaluate(() => { (window as unknown as {__alive?: boolean}).__alive = true; });
  const regions = page.waitForResponse(response =>
    response.request().method() === 'GET' && new URL(response.url()).pathname === '/__studio/regions');
  await page.evaluate(() => document.dispatchEvent(new Event('cicada:shell-refresh')));
  const regionsResponse = await regions;
  assert.ok(regionsResponse.status() < 400, `the regions refresh must succeed, got ${regionsResponse.status()}`);
  await page.locator('#studio-shell[data-shell-actions="ready"]').waitFor();
  assert.equal(await page.evaluate(() => (window as unknown as {__alive?: boolean}).__alive === true), true, 'returning the select to its original value refreshes in place without a document reload');
  assert.ok(!(await page.locator('#studio-refresh-notice').isVisible()), 'no unsaved-work notice after returning to the original value');
  assert.deepEqual(errors, []);
  await page.close();
});

test('Takes dock keeps the vocal surface mounted across tab and view changes', async () => {
  const {page, errors} = await openShell('?dock=takes');
  assert.deepEqual(await page.locator('#detail-tabs > [role=tablist] [role=tab]').allTextContents(), ['Clip', 'Device', 'Automation', 'Takes']);
  assert.equal(await page.locator('#detail-tab-takes').getAttribute('aria-selected'), 'true');
  assert.equal(await page.locator('#cicada-vocals').count(), 1);
  assert.equal(await page.locator('#detail-panel-takes #cicada-vocals').count(), 1);
  await page.evaluate(() => { window.__vocalMount = document.querySelector('#cicada-vocals'); });
  await page.locator('#detail-tab-clip').click();
  await page.locator('#view-tab-mixer').click();
  await page.locator('#detail-tab-takes').click();
  assert.equal(await page.evaluate(() => window.__vocalMount === document.querySelector('#cicada-vocals')), true);
  assert.equal(new URL(page.url()).searchParams.get('dock'), 'takes');
  assert.deepEqual(errors, []);
  await page.close();
});

// Capture state has one publisher for the page. On /studio the Takes engine
// starts it; without it the status would stay on its initial line forever.
test('a fresh shell load publishes native capture status', async () => {
  const {page} = await openShell('?tab=arrange');
  await page.waitForFunction(() => {
    const status = document.querySelector('[data-capture-status]');
    return status && status.textContent.trim() !== '' && !/Refreshing native capture/.test(status.textContent);
  }, null, {timeout: 15_000});
  await page.close();
});

// Live and the Sampler both claim letter keys and both stay mounted. The Sampler
// stops the event at the document when it plays, so a probe on window sees the
// key only if the Sampler did not take it.
test('the closed Sampler does not take the Live keyboard', async () => {
  const {page} = await openShell('?tab=session');
  await page.waitForFunction(() => document.querySelector('#browser-sampler') && document.querySelector('[data-live-control]'));
  await page.evaluate(() => { window.__keys = []; window.addEventListener('keydown', event => window.__keys.push(event.key)); });
  await focusWorkspace(page);
  await page.keyboard.press('a');
  assert.deepEqual(await page.evaluate(() => window.__keys), ['a'], 'with the Sampler section closed, a reaches Live');
  await page.locator('#library-tab-samples').click();
  await page.keyboard.press('a');
  assert.deepEqual(await page.evaluate(() => window.__keys), ['a'], 'with the Sampler section open and focused, the Sampler owns the key');
  await page.close();
});

// Live capture needs an active transport even with null audio. Start it
// explicitly so this scenario exercises the retained-take path in CI.
test('a finished Live note take shows its review and commit controls without a manual reload', async () => {
  const {page, requests} = await openShell('?tab=session');
  const record = page.locator('[data-live-control="record"]');
  await page.locator('#transport-form button[value=play]').click();
  await page.waitForFunction(() => document.querySelector('[data-live-control="record"]:not([disabled])'), null, {timeout: 15_000});
  await page.evaluate(() => { window.__alive = true; });
  await record.click();
  await page.keyboard.down('a');
  await page.waitForTimeout(150);
  await page.keyboard.up('a');
  await page.locator('[data-live-control="finish"]').click();
  await page.locator('.note-preview').waitFor({timeout: 15_000});
  assert.ok(await page.locator('.note-preview form[action="/__actions/note-commit"], .note-preview form[action$="note-commit"]').count() > 0, 'review shows the commit form');
  assert.equal(await page.evaluate(() => window.__alive === true), true, 'the page was not replaced by the refresh');
  await page.locator('#transport-form button[value=stop]').click();
  await waitUntil(async () => !(await (await page.request.get(new URL('/api/transport', process.env.CICADA_STUDIO_URL).href)).json()).playing, 'capture check stops the disposable transport');
  await page.locator('.note-preview button[value=discard]').click();
  await page.locator('.note-preview').waitFor({state: 'hidden'});
  await page.close();
});

// Pads load without audio hardware: the upload decodes in the browser's own
// audio context, as the sampler regression does. Record one hit, check the
// unsaved performance blocks a refresh, resample, and check that the accepted
// performance no longer blocks it, so the shell refreshes by itself.
test('a sampler resample from the shell refreshes Arrange and the Code lens', {timeout: 120_000}, async () => {
  const {page, requests} = await openShell('?tab=arrange');
  const base = new URL(process.env.CICADA_STUDIO_URL);
  const {context} = await sharedBrowser();
  const current = await (await context.request.get(new URL('/api/state', base).href)).json();
  // CI reuses the continuity fixture, whose scenes and song have no Session
  // arrangement. Give this scenario a real placement destination before it
  // resamples, so it exercises both the saved score and the Arrange view.
  if (!/^arrange\s*\{/m.test(current.source)) {
    const source = current.source.replace(/^song\s*\{[^}]*\}/m, 'arrange { place shell-backing keys continuity { at=@1.1.1 length=4bars } }');
    assert.notEqual(source, current.source, 'the disposable song fixture became an arrangement');
    const csrf = await page.locator('input[name=csrf_token]').first().inputValue();
    const response = await context.request.post(new URL('/__actions/source', base).href, {
      form: {csrf_token: csrf, generation: await page.locator('#undo-form input[name=generation]').inputValue(), source_revision: await page.locator('#undo-form input[name=source_revision]').inputValue(), revision: current.revision, content: source, __gosx_return_to: '/studio?tab=arrange'},
      maxRedirects: 0,
    });
    assert.equal(response.status(), 303, 'the arrangement fixture saved');
    const saved = await (await context.request.get(new URL('/api/state', base).href)).json();
    assert.equal(saved.source, source, 'the service accepted the arrangement fixture');
    await page.evaluate(() => document.dispatchEvent(new Event('cicada:shell-refresh')));
    await page.waitForFunction(rev => document.querySelector('#undo-form input[name=revision]')?.value === rev, saved.revision);
    await page.locator('#studio-shell').waitFor();
  }
  const frames = 24000, wav = Buffer.alloc(44 + frames * 8);
  wav.write('RIFF'); wav.writeUInt32LE(wav.length - 8, 4); wav.write('WAVEfmt ', 8); wav.writeUInt32LE(16, 16);
  wav.writeUInt16LE(3, 20); wav.writeUInt16LE(2, 22); wav.writeUInt32LE(48000, 24); wav.writeUInt32LE(384000, 28);
  wav.writeUInt16LE(8, 32); wav.writeUInt16LE(32, 34); wav.write('data', 36); wav.writeUInt32LE(frames * 8, 40);
  for (let i = 0; i < frames; i++) { wav.writeFloatLE(.35 * Math.sin(i * 2 * Math.PI * 220 / 48000), 44 + i * 8); wav.writeFloatLE(.2 * Math.sin(i * 2 * Math.PI * 330 / 48000), 48 + i * 8); }
  const openSampler = async () => {
    await page.locator('#library-tab-samples').click();
  };
  await openSampler();
  await page.locator('input[type=file][name=audio]').setInputFiles({name: 'Shell regression.wav', mimeType: 'audio/wav', buffer: wav});
  await page.getByRole('button', {name: 'Import and chop WAV', exact: true}).click();
  await page.waitForFunction(() => document.querySelectorAll('[data-sampler-pad]:not([disabled])').length > 0, null, {timeout: 45_000});
  await openSampler();
  // A waveform boundary drag writes the pad editor through a synthetic input
  // event. The unsaved boundary holds a refresh back until it is saved.
  const endField = page.locator('#sampler-pad-editor form [name=end]');
  const endBefore = await endField.inputValue();
  const canvas = page.locator('[data-sampler-wave]');
  await canvas.scrollIntoViewIfNeeded();
  const wave = await canvas.boundingBox();
  await page.mouse.move(wave.x + wave.width / 16, wave.y + wave.height / 2);
  await page.mouse.down();
  await page.mouse.move(wave.x + wave.width / 10, wave.y + wave.height / 2, {steps: 5});
  await page.mouse.up();
  assert.notEqual(await endField.inputValue(), endBefore, 'the drag moved the end boundary');
  await page.evaluate(() => { window.__alive = true; document.dispatchEvent(new Event('cicada:shell-refresh')); });
  await page.locator('#studio-refresh-notice').waitFor({state: 'visible'});
  assert.equal(await page.evaluate(() => window.__alive === true), true, 'the unsaved boundary survived the refresh request');
// Saving the pad accepts it. Wait for the service to hold the new bank, then
  // ask for a refresh: a saved boundary no longer holds the refresh back, and
  // the shell refreshes in place.
  const bank = async () => (await context.request.get(new URL('/api/sampler', base).href)).json();
  const bankBefore = (await bank()).bankRevision;
  await page.getByRole('button', {name: 'Save pad', exact: true}).click();
  const deadline = Date.now() + 20_000;
  while ((await bank()).bankRevision === bankBefore && Date.now() < deadline) await new Promise(resolve => setTimeout(resolve, 100));
  assert.notEqual((await bank()).bankRevision, bankBefore, 'the pad saved');
  await page.waitForURL(url => url.pathname === '/studio' && url.searchParams.get('pad') === '1');
  await page.locator('#studio-shell[data-shell-actions="ready"]').waitFor();
  await page.waitForFunction(() => document.querySelectorAll('[data-sampler-pad]:not([disabled])').length > 0);
  await waitUntil(async () => !(await endField.evaluate(node => node.hasAttribute('data-edited'))), 'the saved pad clears its edited marker');
  assert.equal(new URL(page.url()).pathname, '/studio', 'the accepted managed pad save stays in the shell');
  const regionsResponse = page.waitForResponse((response) => {
    const url = new URL(response.url());
    return response.request().method() === 'GET' && url.pathname === '/__studio/regions';
  });
  await page.evaluate(() => document.dispatchEvent(new Event('cicada:shell-refresh')));
  const response = await regionsResponse;
  assert.ok(response.ok(), 'the regions refresh succeeded');
  assert.equal(await page.evaluate(() => window.__alive === true), true, 'the page was not replaced by the refresh');
  assert.ok(!(await page.locator('#studio-refresh-notice').isVisible()), 'no notice after the refresh');
  await page.waitForFunction(() => document.querySelectorAll('[data-sampler-pad]:not([disabled])').length > 0, null, {timeout: 45_000});
  await openSampler();
  await page.getByRole('button', {name: 'Record pads', exact: true}).click();
  await page.keyboard.press('1');
  const hits = async () => JSON.parse(await page.locator('[data-sampler-resample] input[name=performance]').inputValue()).hits.length;
  await page.waitForFunction(() => JSON.parse(document.querySelector('[data-sampler-resample] input[name=performance]').value).hits.length === 1);
  // Recording has a 100 ms lead-in and rounds hits to the next sixteenth.
  // Let the scheduled hit start; Stop intentionally cancels future hits.
  await page.waitForTimeout(250);
  await page.getByRole('button', {name: 'Stop pads', exact: true}).click();
  assert.equal(await hits(), 1);
  // The unsaved performance is protected from an automatic refresh.
  await page.evaluate(() => { window.__alive = true; document.dispatchEvent(new Event('cicada:shell-refresh')); });
  await page.locator('#studio-refresh-notice').waitFor({state: 'visible'});
  assert.equal(await page.evaluate(() => window.__alive === true), true, 'the unresampled performance survived the refresh request');
  // After a confirmed resample the same request goes through.
  await page.evaluate(() => { window.__alive = true; });
  await page.locator('[data-sampler-resample] form [name=newName]').fill('shell-print');
  await page.getByRole('button', {name: 'Resample performance', exact: true}).click();
  await page.waitForFunction(() => {
    const status = document.querySelector('[data-sampler-status]')?.textContent || '';
    if (status.startsWith('Resampling failed')) throw new Error(status);
    return document.querySelector('#studio-code textarea')?.value.includes('shell-print');
  }, null, {timeout: 60_000});
  assert.equal(await page.evaluate(() => window.__alive === true), true, 'the shell refreshed by itself');
  assert.ok(!(await page.locator('#studio-refresh-notice').isVisible()), 'no notice after the accepted resample');
  await page.close();
});

test('arrow keys, Home and End move between tabs inside the tab list', async () => {
  const {page} = await openShell();
  const first = page.locator('#view-tab-arrange');
  await first.focus();
  await page.keyboard.press('ArrowRight');
  assert.equal(await page.evaluate(() => document.activeElement.id), 'view-tab-session');
  await page.keyboard.press('End');
  assert.equal(await page.evaluate(() => document.activeElement.id), 'view-tab-create');
  await page.keyboard.press('Home');
  assert.equal(await page.evaluate(() => document.activeElement.id), 'view-tab-arrange');
  await page.keyboard.press('ArrowLeft');
  assert.equal(await page.evaluate(() => document.activeElement.id), 'view-tab-create', 'Left wraps');
  await page.keyboard.press('Enter');
  await page.locator('#view-tab-create[aria-selected="true"]').waitFor();
  assert.ok(await page.locator('#view-panel-create').isVisible());
  // One tab stop: Tab leaves the tab list instead of visiting each tab.
  await page.keyboard.press('Tab');
  assert.ok(!(await page.evaluate(() => document.activeElement.closest('[role="tablist"]'))));
  await page.close();
});

test('Alt+Shift+2 shows the Session view and Alt+Shift+5 the Device tab', async () => {
  const {page} = await openShell();
  await page.keyboard.press('Alt+Shift+Digit2');
  await page.locator('#view-tab-session[aria-selected="true"]').waitFor();
  await page.keyboard.press('Alt+Shift+Digit5');
  await page.locator('#detail-tab-device[aria-selected="true"]').waitFor();
  await page.close();
});

test('Mac Cmd save, undo and redo submit the current score forms and leave text undo to the editor', async () => {
  const {page, requests} = await openShell('', undefined, 'MacIntel');
  await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
  await page.route('**/__actions/**', route => route.fulfill({status: 409, contentType: 'application/json', body: '{"ok":false,"message":"Keyboard dispatch checked."}'}));
  for (const [chord, action] of [['Meta+z', 'undo'], ['Meta+Shift+z', 'redo'], ['Meta+s', 'source']]) {
    await focusWorkspace(page);
    const sent = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === '/__actions/' + action);
    await page.keyboard.press(chord);
    const data = await actionValues(await sent);
    assert.ok(data.csrf_token, chord + ' retains the editor token');
    assert.ok(data.revision, chord + ' retains the displayed revision');
    assert.ok(Object.hasOwn(data, 'fileRevision'), chord + ' retains the file revision');
    if (action !== 'source') {
      // Undo and Redo run through the shell's edit queue. A refused write
      // blocks it until the saved state is read again, as the queue on / does.
      const retry = page.locator('[data-workspace-retry]');
      await retry.waitFor({state: 'visible'});
      await retry.click();
      await retry.waitFor({state: 'hidden'});
    }
  }
  const editor = page.locator('#score textarea').first();
  await editor.focus();
  const before = actionPosts(requests).length;
  await page.keyboard.press('Meta+z');
  await page.keyboard.press('Meta+Shift+z');
  await page.waitForTimeout(100);
  assert.equal(actionPosts(requests).length, before, 'typing undo never undoes the saved project');
  const saved = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === '/__actions/source');
  await page.keyboard.press('Meta+s');
  assert.ok(Object.hasOwn(await actionValues(await saved), 'content'), 'Cmd+S works while editing score text');
  await page.close();
});

test('shell Space toggles actual playback, Home returns to start, and Audio unlocks after stop', async () => {
  const {page} = await openShell();
  await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
  await page.locator('.shell-status').getByRole('button', {name: /^Audio\b/}).click();
  let playing = false;
  await page.route('**/api/transport', route => route.fulfill({contentType: 'application/json', body: JSON.stringify({playing, bar: 1, step: 1})}));
  await page.route('**/api/audio/config?runtime=1', route => route.fulfill({contentType: 'application/json', body: JSON.stringify({playing, runtime: {}, options: {periodFrames: 128}})}));
  await page.route('**/__actions/transport', route => route.fulfill({status: 409, contentType: 'application/json', body: '{"ok":false,"message":"Keyboard dispatch checked."}'}));
  for (const [chord, action] of [['Space', 'play'], ['Space', 'pause'], ['Home', 'home']]) {
    await focusWorkspace(page);
    const sent = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === '/__actions/transport');
    const responded = page.waitForResponse(response => response.request().method() === 'POST' && new URL(response.url()).pathname === '/__actions/transport');
    await page.keyboard.press(chord);
    assert.equal((await actionValues(await sent)).action, action);
    await responded;
    await page.waitForFunction(() => !document.querySelector('#studio-shell form[data-gosx-form-state=pending], #studio-shell form[data-gosx-form-state=submitting]'));
    if (action === 'play') {
      playing = true;
      await page.waitForFunction(() => document.querySelector('[data-audio-routing]').disabled);
    }
  }
  playing = false;
  await page.waitForFunction(() => !document.querySelector('[data-audio-routing]').disabled);
  assert.ok(await page.locator('[data-audio-lock-notice]').isHidden());
  await page.close();
});

test('shell queues Play then Stop in click order without closing open Arrange drafts (#394)', async () => {
  const {page} = await openShell('?tab=arrange');
  await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();

  const details = page.locator('#arrangement details').filter({has: page.locator('input[name=title]')}).first();
  if (!(await details.evaluate(node => node.open))) {
    await details.locator('summary').click();
  }
  const titleInput = details.locator('input[name=title]');
  await titleInput.fill('Unsaved Draft Title');

  const sentActions = [];
  let releaseFirst;
  const firstInFlight = new Promise(resolve => { releaseFirst = resolve; });
  let releaseWait;
  const firstArrived = new Promise(resolve => { releaseWait = resolve; });

  await page.route('**/__actions/transport', async route => {
    const req = route.request();
    const data = await actionValues(req);
    sentActions.push(data.action);
    if (sentActions.length === 1) {
      releaseWait();
      await firstInFlight;
    }
    await route.continue();
  });

  await page.locator('#transport-form button[value=play]').click();
  await firstArrived;
  await page.locator('#transport-form button[value=stop]').click();
  releaseFirst();

  await waitUntil(async () => sentActions.length === 2, 'second transport command must be sent while first is pending');
  assert.deepEqual(sentActions, ['play', 'stop']);
  await waitUntil(async () => {
    const res = await page.request.get(new URL('/api/transport', process.env.CICADA_STUDIO_URL).href);
    const state = await res.json();
    return state.playing === false;
  }, 'transport should end stopped');
  assert.equal(await details.evaluate(node => node.open), true, 'open Arrange popover must stay open');
  assert.equal(await titleInput.inputValue(), 'Unsaved Draft Title', 'open Arrange draft must not be replaced');
  await page.close();
});

test('Mac record shortcut starts and finishes the chosen vocal take', async () => {
  const {page} = await openShell('', undefined, 'MacIntel');
  await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
  await page.locator('#detail-tab-takes').click();
  await page.locator('#detail-tab-takes[aria-selected="true"]').waitFor();
  if (!(await page.locator('.vocal-record select[name=track] option[value=keyboard-vocal]').count())) {
    const addTrack = page.locator('.vocal-setup form[action="/__actions/clip"]');
    await addTrack.locator('input[name=newName]').fill('keyboard-vocal');
    await addTrack.locator('button[type=submit]').click();
    await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
    await page.locator('#detail-tab-takes').click();
    await page.locator('#detail-tab-takes[aria-selected="true"]').waitFor();
  }
  await page.locator('.vocal-record select[name=track] option[value=keyboard-vocal]').waitFor({state: 'attached'});
  // Set up the chosen track without creating an unrelated unsaved form draft.
  await page.locator('.vocal-record select[name=track]').evaluate(node => { node.value = 'keyboard-vocal'; });
  await page.locator('#detail-tab-clip').click();
  await page.locator('#detail-tab-clip[aria-selected="true"]').waitFor();
  let active = '';
  await page.route('**/api/capture', route => route.fulfill({contentType: 'application/json', body: JSON.stringify({activeCapture: active, capture: active ? {recording: true} : null})}));
  await page.route('**/__actions/take', route => route.fulfill({status: 409, contentType: 'application/json', body: '{"ok":false,"message":"Keyboard dispatch checked."}'}));
  for (const action of ['record', 'stop']) {
    if (action === 'stop') {
      active = 'keyboard-active';
      await page.waitForFunction(() => !document.querySelector('.vocal-record [data-capture-control=stop]').disabled);
    }
    await focusWorkspace(page);
    const sent = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === '/__actions/take');
    await page.keyboard.press('Meta+Shift+r');
    const data = await actionValues(await sent);
    assert.equal(data.action, action);
    if (action === 'record') {
      assert.equal(data.track, 'keyboard-vocal');
      await page.locator('#detail-tab-takes[aria-selected="true"]').waitFor();
    }
  }
  await page.evaluate(() => { (window as unknown as { __alive?: boolean }).__alive = true; });
  await page.route('**/__studio/regions?**', async route => {
    const url = new URL(route.request().url());
    const ids = url.searchParams.get('ids');
    if (ids) url.searchParams.set('ids', ids.replace(/dock-takes:[^,]*/, 'dock-takes:'));
    const response = await route.fetch({ url: url.href });
    const body = await response.json();
    const region = body.regions?.find((r: { id?: string }) => r.id?.startsWith('dock-takes'));
    if (region?.html) region.html = region.html.replace('Choose the best phrases</h3>', 'Choose the best phrases</h3><p data-test-take>keyboard-active</p>');
    await route.fulfill({ response, json: body });
  });
  active = '';
  await page.locator('#detail-panel-takes [data-test-take]').waitFor();
  assert.equal(await page.locator('#detail-panel-takes [data-test-take]').textContent(), 'keyboard-active');
  assert.equal(await page.evaluate(() => (window as unknown as { __alive?: boolean }).__alive), true);
  await page.close();
});

test('shell scene keys submit the corresponding launch-matrix scene', async () => {
  const {page} = await openShell('?tab=session');
  await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
  await page.route('**/__actions/launch', route => route.fulfill({status: 409, contentType: 'application/json', body: '{"ok":false,"message":"Keyboard dispatch checked."}'}));
  const scene = page.waitForRequest(request => request.method() === 'POST' && new URL(request.url()).pathname === '/__actions/launch');
  await focusWorkspace(page);
  await page.keyboard.press('F2');
  assert.deepEqual(JSON.parse((await actionValues(await scene)).command), {action: 'launch', scene: 'alternate'});
  await page.close();
});

test('starting a musical part preserves the song and undoes in one step', {timeout:60_000}, async () => {
  for (const [name,viewport] of [['desktop',{width:1440,height:900}],['phone',{width:390,height:800}]]) {
    const {page,errors} = await openShell('dock=clip'+(name === 'phone' ? '&region=detail' : ''),viewport);
    try {
      const snapshot = async () => (await page.request.get(new URL('/api/state',process.env.CICADA_STUDIO_URL).href)).json();
      const before = await snapshot();
      const privateDraft = before.source.replace(/\r\n/g,'\n')+'\n// Unsaved idea while arranging\n';
      if (name === 'desktop') {
        if (!(await page.locator('#studio-code > details').evaluate(node=>node.open))) await page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]').click();
        await page.locator('#studio-code textarea').first().fill(privateDraft);
        await page.getByText('Recovery copy kept on this device. Use Save file to apply edits to the song.', {exact:true}).waitFor();
      }
      if (name === 'desktop') {
        const handle = await page.getByRole('separator',{name:'Resize Detail dock',exact:true}).boundingBox();
        await page.mouse.move(handle.x+handle.width/2,handle.y+4);
        await page.mouse.down();
        await page.mouse.move(handle.x+handle.width/2,handle.y-236,{steps:8});
        await page.mouse.up();
      }
      const create = page.locator('#patterns [data-gosx-key="create-pattern-"]');
      await create.locator('summary').click();
      const form = create.locator('form');
      const pattern = 'browser-idea-'+name;
      await form.locator('[name=newName]').fill(pattern);
      await form.locator('[name=starter]').selectOption('pulse');
      await form.locator('[name=length]').fill('16');
      if (process.env.CICADA_SHELL_PROOF_DIR) {
        await fs.promises.mkdir(process.env.CICADA_SHELL_PROOF_DIR,{recursive:true});
        await form.locator('[name=starter]').scrollIntoViewIfNeeded();
        await page.screenshot({path:path.join(process.env.CICADA_SHELL_PROOF_DIR,name+'-starter-form.png')});
      }
      await form.getByRole('button',{name:'Create pattern',exact:true}).click();
      await page.waitForURL(url => url.searchParams.get('pattern') === pattern);
      const created = await snapshot();
      assert.ok(created.valid && created.source.includes('pattern '+pattern+' '),'a real editable pattern was created');
      assert.ok(created.source.includes(before.source.trimEnd()),'existing music and comments remain intact');
      assert.notEqual(created.revision,before.revision);
      if (process.env.CICADA_SHELL_PROOF_DIR) await page.screenshot({path:path.join(process.env.CICADA_SHELL_PROOF_DIR,name+'-created-part.png')});
      await page.locator('#undo-form button').click();
      await waitUntil(async () => (await snapshot()).source === before.source,'Undo restores the saved source');
      assert.equal((await snapshot()).source,before.source,'one Undo restores the entire original song');
      // The saved Undo asks the shell to refresh, and with nothing unsaved it
      // refreshes in place. Wait until the revision field matches the saved
      // score, then for the shell to be ready again.
      await page.waitForFunction((revision) => document.querySelector('#undo-form input[name="revision"]')?.value === revision, before.revision);
      await page.locator('#studio-shell[data-shell-actions="ready"]').waitFor();
      if (name === 'desktop') {
        assert.equal(await page.locator('#studio-code textarea').first().inputValue(),privateDraft,'song Undo retains the unsaved Code draft');
        if (!(await page.locator('#studio-code > details').evaluate(node=>node.open))) await page.locator('.shell-pane-toggle[data-pane=code][data-pane-action=show]').click();
        await page.getByRole('button',{name:'Discard draft',exact:true}).click();
        await waitUntil(async()=>await page.locator('.source-draft-note').count()===0,'the scenario retires its private draft');
      }
      assert.deepEqual(errors,[]);
    } finally { await page.close(); }
  }
});

test('part loops preserve paused playback and drafts with keyboard control', {timeout:60_000}, async () => {
  for (const [name,viewport] of [['desktop',{width:1440,height:900}],['phone',{width:390,height:800}]]) {
    const {page,errors} = await openShell('dock=clip'+(name === 'phone' ? '&region=detail' : ''),viewport);
    try {
      const state = async path => (await page.request.get(new URL('/api/'+path,process.env.CICADA_STUDIO_URL).href)).json();
      const original = await state('state');
      if (name === 'desktop') {
        const handle = await page.getByRole('separator',{name:'Resize Detail dock',exact:true}).boundingBox();
        await page.mouse.move(handle.x+handle.width/2,handle.y+4);
        await page.mouse.down();
        await page.mouse.move(handle.x+handle.width/2,handle.y-236,{steps:8});
        await page.mouse.up();
      }
      await page.locator('#transport-form button[value=play]').click();
      await waitUntil(async () => { const t = await state('transport'); return t.playing && t.bar>1; },'song advances before preview');
      await page.locator('#transport-form button[value=pause]').click();
      await waitUntil(async () => !(await state('transport')).playing,'song pauses before preview');
      const paused = await state('transport');
      assert.ok(paused.bar>1 || paused.step>1,'preview proof pauses away from the beginning');
      await page.waitForFunction(position => ['bar','step'].every(key =>
        Number(document.querySelector('.position [data-gosx-live-bind='+key+']').textContent) === position[key]),paused);
      if (name === 'phone') await page.locator('.shell-phone-nav a').filter({hasText:'Code'}).click();
      const editor = page.locator('#score textarea');
      // A textarea reports \n line breaks; a source saved through a form keeps \r\n.
      const draft = original.source.replace(/\r\n/g,'\n')+'\n// Unsaved part-loop draft\n';
      await editor.fill(draft);
      if (name === 'phone') await page.locator('.shell-phone-nav a').filter({hasText:'Edit'}).click();
      const preview = page.locator('#cicada-pattern-preview[data-sounds-ready=true]');
      await preview.waitFor();
      const selector = preview.locator('[data-pattern-preview-track]');
      const choices = await selector.locator('option').evaluateAll(nodes => nodes.map(node => node.value));
      await selector.selectOption(choices.at(-1));
      const button = preview.locator('[data-sound-preview]');
      await page.waitForFunction(() => document.documentElement.getAttribute('data-gosx-navigation-state') === 'idle');
      await page.evaluate(() => {
        window.__partLoopProof = {editor:document.querySelector('#score textarea'),navigations:0};
        document.addEventListener('gosx:navigate',() => window.__partLoopProof.navigations++);
      });
      for (const key of ['Enter','Space']) {
        await button.press(key);
        await page.waitForFunction(() => document.querySelector('#cicada-pattern-preview [data-sound-preview]').textContent === 'Stop');
        const during = await state('transport'), saved = await state('state');
        assert.equal(during.playing,false);
        assert.equal(during.bar,paused.bar);
        assert.equal(during.step,paused.step);
        assert.equal(saved.source,original.source);
        assert.equal(saved.revision,original.revision);
        assert.equal(await editor.inputValue(),draft);
        assert.deepEqual(await page.evaluate(() => ({sameEditor:window.__partLoopProof.editor === document.querySelector('#score textarea'),navigations:window.__partLoopProof.navigations})),
          {sameEditor:true,navigations:0},'preview retains the mounted editor without navigating');
        if (key === 'Space' && process.env.CICADA_SHELL_PROOF_DIR) {
          await fs.promises.mkdir(process.env.CICADA_SHELL_PROOF_DIR,{recursive:true});
          await page.screenshot({path:path.join(process.env.CICADA_SHELL_PROOF_DIR,name+'-part-loop.png')});
        }
        await button.press('Escape');
        await page.waitForFunction(() => document.querySelector('#cicada-pattern-preview [data-sound-preview]').textContent === 'Loop part');
      }
      assert.deepEqual(errors,[]);
      if (name === 'phone') await page.locator('.shell-phone-nav a').filter({hasText:'Code'}).click();
      await editor.fill(original.source);
    } finally { await page.close(); }
  }
});

test.after(async () => { if (shared) await shared.browser.close(); }, {timeout: 15000});

test('Library filters and selects sounds without writing the score', async () => {
  const {page} = await openShell('');
  try {
    const writes = [];
    page.on('request', request => { if (request.method() === 'POST') writes.push(request.url()); });
    const root = page.locator('#cicada-sounds[data-sounds-ready=true]');
    await root.waitFor();
    await root.getByRole('searchbox', {name:'Search sounds'}).fill('sIlK');
    assert.equal(await root.locator('[data-instrument-patch]:visible').count(), 1);
    await root.locator('[data-instrument-patch="silk-pluck"]').press('Enter');
    assert.equal(await root.locator('[data-sound-detail]:not([hidden])').count(), 1);
    assert.equal(await root.locator('[data-instrument-patch="silk-pluck"]').getAttribute('aria-pressed'), 'true');
    await root.getByRole('searchbox', {name:'Search sounds'}).fill('no-such-sound');
    assert.equal(await root.getByText('No sounds match').isVisible(), true);
    await page.locator('#library-tab-samples').click();
    await page.locator('#library-tab-takes').click();
    await page.locator('#library-tab-sounds').click();
    assert.deepEqual(writes, []);
  } finally { await page.close(); }
});

test('sound designer renders a private velocity blend and publishes it in one Undo', {timeout: 90000}, async () => {
  const {page, errors} = await openShell('', {width:1440,height:900}, undefined, {codeOpen:false});
  const snapshot = async () => (await page.request.get(new URL('/api/state',process.env.CICADA_STUDIO_URL).href)).json();
  const capture = async name => {
    if (!process.env.CICADA_SHELL_PROOF_DIR) return;
    await fs.promises.mkdir(process.env.CICADA_SHELL_PROOF_DIR,{recursive:true});
    await page.screenshot({path:path.join(process.env.CICADA_SHELL_PROOF_DIR,name+'.png'),fullPage:true});
  };
  try {
    const original = await snapshot();
    const library = page.locator('#cicada-sounds[data-sounds-ready=true]');
    await library.getByLabel('Sound family').selectOption('Keys');
    await library.getByLabel('Search sounds').fill('piano felt tines');
    assert.equal(await library.locator('[data-instrument-patch]:visible').count(),1);
    assert.equal(await library.locator('[data-sound-detail]:not([hidden])').getAttribute('data-sound-detail'),'felt-tines');
    await library.getByRole('link',{name:'Shape & layer',exact:true}).click();
    const form = page.locator('.design-form[data-design-ready=true]');
    await form.waitFor();
    const a = form.getByLabel('Layer A sound'), b = form.getByLabel('Layer B sound');
    assert.equal(await a.inputValue(),'felt-tines');
    assert.equal(await b.inputValue(),'');
    await b.selectOption('wire-harp');
    const attack = form.locator('fieldset:visible input[name="a.attack"]');
    await attack.press('ArrowRight');
    assert.equal(await attack.inputValue(),'5');
    await form.getByRole('button',{name:'Reset Layer A'}).click();
    assert.equal(await attack.inputValue(),'4');
    await attack.press('ArrowRight');
    await form.getByRole('button',{name:'Fall'}).click();
    assert.equal(await form.locator('[name=soft]').inputValue(),'100');
    await form.getByRole('button',{name:'Rise'}).click();
    await form.locator('[name=hard]').press('ArrowLeft');
    await form.locator('[name=instrument]').fill('night-wire');
    await form.locator('[name=track]').fill('night-keys');
    const wav = page.waitForResponse(r => r.url().includes('/media/instrument-draft?'));
    await form.getByText('Render preview',{exact:true}).click();
    const response = await wav;
    assert.equal(response.headers()['content-type'],'audio/wav');
    await page.waitForFunction(() => document.querySelector('.design-form audio')?.readyState >= 2);
    assert.ok(await form.locator('audio').evaluate(audio => audio.paused && audio.duration > 2));
    assert.equal((await snapshot()).source,original.source);
    await capture('designer-desktop');
    if (process.env.CICADA_SHELL_PROOF_DIR) {
      await fs.promises.writeFile(path.join(process.env.CICADA_SHELL_PROOF_DIR,'night-wire.wav'),await response.body());
    }
    await page.setViewportSize({width:390,height:844});
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
    await capture('designer-phone');
    await page.setViewportSize({width:1440,height:900});
    await form.getByRole('button',{name:'Add to song'}).click();
    await page.locator('#studio-shell[data-shell-actions="ready"]').waitFor();
    const added = await snapshot();
    for (const fragment of ['instrument night-wire {','param soft_mix = 0','param hard_mix = 0.99','param a_attack = 5ms','param b_bark','track night-keys night-wire {}']) {
      assert.ok(added.source.includes(fragment),fragment);
    }
    await page.locator('#undo-form button').click();
    await waitUntil(async () => (await snapshot()).source === original.source,'Undo restores the entire original source');
    await library.getByRole('link',{name:'Sound designer',exact:true}).click();
    await form.waitFor();
    await form.locator('[name=instrument]').fill('custom-voice');
    await form.getByRole('button',{name:'Edit graph'}).click();
    const declaration = await page.getByLabel('Instrument graph',{exact:true}).inputValue();
    for (const part of ['instrument custom-voice {', 'a_signal', 'b_signal', 'soft_mix + (hard_mix - soft_mix) * velocity']) {
      assert.ok(declaration.includes(part),part);
    }
    assert.equal((await snapshot()).source,original.source);
    assert.deepEqual(errors,[]);
  } catch(error) {
    await capture('designer-failure');
    throw error;
  } finally { await page.close(); }
});
