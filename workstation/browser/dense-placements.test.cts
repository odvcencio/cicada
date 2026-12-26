// Real Studio edits on a disposable score. The silent WAV provides a gain handle.
'use strict';
const assert=require('node:assert/strict');
const fs=require('node:fs');
const path=require('node:path');
const {createHash}=require('node:crypto');
const test=require('node:test');

const marker='// dense placement controls: disposable Studio fixture';
if(process.argv[2]==='--write-fixture'){
  const file=process.argv[3], wav=Buffer.alloc(44+48000*2);
  wav.write('RIFF');wav.writeUInt32LE(wav.length-8,4);wav.write('WAVEfmt ',8);
  wav.writeUInt32LE(16,16);wav.writeUInt16LE(1,20);wav.writeUInt16LE(1,22);
  wav.writeUInt32LE(48000,24);wav.writeUInt32LE(96000,28);wav.writeUInt16LE(2,32);
  wav.writeUInt16LE(16,34);wav.write('data',36);wav.writeUInt32LE(wav.length-44,40);
  fs.writeFileSync(path.join(path.dirname(file),'silent.wav'),wav,{flag:'wx'});
  const digest=createHash('sha256').update(wav).digest('hex');
  const rows=Array.from({length:40},(_,i)=>`  place cut${i} bass pulse { at = ${i*1920}ticks length = 960ticks }`);
  fs.writeFileSync(file,`${marker}
cicada 2
tempo 120
asset source "silent.wav" { sha256 = "${digest}" format = wav frames = 48000 rate = 48000Hz channels = 1 }
clip recording source { start = 0frames end = 48000frames }
track voice audio {}
track bass fm_bass {}
pattern pulse { 1 . . . }
arrange {
${rows.join('\n')}
  place mic voice recording { at = 0ticks length = 1920ticks }
}
`,{flag:'wx'});
  process.exit(0);
}

test('closed inspectors load once, keep drafts, and never submit stale or canceled gestures', {timeout:100000},async t=>{
  const base=process.env.CICADA_STUDIO_URL;
  assert.equal(new URL(base).hostname,'127.0.0.1');
  const {chromium}=require(process.env.CICADA_PLAYWRIGHT_MODULE || 'playwright');
  const browser=await chromium.launch({headless:true,executablePath:process.env.CICADA_CHROME_PATH,args:['--no-sandbox','--mute-audio']});
  t.after(()=>browser.close(),{timeout:10000});
  const page=await browser.newPage({viewport:{width:1480,height:1030}});
  page.setDefaultTimeout(14000);
  const errors:string[]=[], reads:string[]=[], writes:string[]=[];
  page.on('pageerror',error=>errors.push(error.message));
  page.on('request',r=>{
    const url=new URL(r.url());
    if(r.method()==='POST' && url.pathname.startsWith('/__actions/') && url.pathname!=='/__actions/live') writes.push(url.pathname);
  });
  let release:()=>void, releaseFocus:()=>void;
  const loading=new Promise<void>(resolve=>releaseFocus=resolve);
  const held=new Promise<void>(resolve=>release=resolve);
  await page.route('**/__studio/regions?**',async route=>{
    const query=new URL(route.request().url()).searchParams;
    if(query.get('ids')!=='placement-inspector:')return route.continue();
    const id=new URL(query.get('location'),base).searchParams.get('placement');
    reads.push(id);
    if(id==='cut16')await held;
    if(id==='cut20')await loading;
    if(id==='cut18' && reads.filter(x=>x===id).length===1) return route.fulfill({status:503,body:'unavailable'});
    if(id==='cut17'){
      const response=await route.fetch(),payload=await response.json();
      payload.generation='stale';
      return route.fulfill({response,json:payload});
    }
    return route.continue();
  });
  const block=(id:string)=>page.locator(`[data-placement-block="${id}"]`);
  const details=(id:string)=>page.locator(`[data-placement-inspector="${id}"]`);
  const open=async()=>{
    await page.goto(new URL('/studio?placement=cut0',base).href);
    await page.locator('#studio-shell[data-shell-placement-editor=ready][data-shell-actions=ready]').waitFor();
    await page.waitForFunction(()=>window.__gosx?.ready===true);
  };
  const state=async()=>(await page.request.get(new URL('/api/state',base).href)).json();
  const revision=()=>page.locator('#undo-form input[name=revision]').inputValue();
  const changed=async(before:string)=>{
    await page.waitForFunction(rev=>{
      const input=document.querySelector<HTMLInputElement>('#undo-form input[name=revision]');
      return input && input.value!==rev && !document.querySelector('[data-gosx-form-state=pending]');
    },before);
    const saved=await state();
    assert.equal(await revision(),saved.revision);
    return saved.source;
  };
  await open();
  const original=(await state()).source;
  assert.ok(original.startsWith(marker));
  const undo=async()=>{
    const before=await revision();
    await page.locator('#undo-form button').click();
    assert.equal(await changed(before),original,'one Undo must restore the exact score');
  };
  assert.equal(await page.locator('[data-placement-deferred]').count(),40);
  assert.equal(await page.locator('[data-placement-command=duplicate]').count(),1);
  assert.equal(await details('cut0').locator('[data-placement-command=duplicate]').count(),1);
  assert.deepEqual(reads,[]);

  // Opening an inspector directly is a read. Reopening it preserves a draft.
  const summary=details('cut33').locator(':scope > summary');
  await summary.click();
  const input=details('cut33').locator('form').first().locator('[name=length]');
  await input.fill('700ticks');
  await summary.click();
  await summary.click();
  assert.equal(await input.inputValue(),'700ticks');
  assert.deepEqual(reads,['cut33']);
  assert.deepEqual(writes,[]);
  await input.fill(await input.evaluate((e:HTMLInputElement)=>e.defaultValue));
  const focus=details('cut20');
  await focus.locator(':scope > summary').click();
  await focus.locator('[aria-busy=true]').waitFor();
  await focus.getByText('Open placement controls').focus();
  releaseFocus();
  await page.waitForFunction(()=>document.activeElement?.matches('#placement-cut20 select[name=track]'));
  const retry=details('cut18');
  await retry.locator(':scope > summary').click();
  await retry.getByText(/could not load this placement/).waitFor();
  assert.equal(await retry.locator('form').count(),0);
  await retry.locator(':scope > summary').click();
  await retry.locator(':scope > summary').click();
  await retry.locator('select[name=track]').waitFor();
  assert.ok(await retry.locator(':scope > summary').evaluate(e=>document.activeElement===e));
  assert.equal(reads.filter(id=>id==='cut18').length,2);
  assert.deepEqual(writes,[]);
  await open();

  // A delayed read can populate controls, but cannot commit after Escape.
  await block('cut16').locator('.placement-select').press('ArrowRight');
  await details('cut16').locator('[aria-busy=true]').waitFor({state:'attached'});
  await page.keyboard.press('Escape');
  release();
  await details('cut16').locator('[data-placement-fields]').waitFor({state:'attached'});
  await block('cut17').locator('.placement-select').press('ArrowRight');
  await details('cut17').getByText(/arrangement changed/).waitFor({state:'attached'});
  assert.equal(await details('cut17').locator('form').count(),0,'wrong generation mounted');
  assert.equal(await details('cut17').getByText('Open placement controls').count(),1);
  assert.deepEqual(writes,[]);
  assert.equal((await state()).source,original);

  // The first key on a previously offscreen placement must save.
  const before=await revision();
  await block('cut39').locator('.placement-select').press('ArrowRight');
  assert.notEqual(await changed(before),original);
  assert.equal(await block('cut39').getAttribute('data-placement-at'),String(39*1920+240));
  assert.equal(reads.filter(id=>id==='cut39').length,1,'toggle and key fetched different copies');
  assert.deepEqual(writes,['/__actions/arrange']);
  await undo();
  await open();

  const resize=block('cut32').locator('[data-placement-resize]');
  await resize.scrollIntoViewIfNeeded();
  const box=await resize.boundingBox(), x=box.x+box.width/2,y=box.y+box.height/2;
  const dragStart=await revision();
  await page.mouse.move(x,y);
  await page.mouse.down();
  await page.mouse.move(x-10,y,{steps:4});
  await page.mouse.up();
  assert.notEqual(await changed(dragStart),original);
  assert.ok(Number(await block('cut32').getAttribute('data-placement-length'))<960);
  await undo();
  await open();

  const audioStart=await revision();
  await block('mic').locator('[data-clip-handle=gainDB]').press('ArrowDown');
  assert.notEqual(await changed(audioStart),original);
  assert.ok(Number(await block('mic').getAttribute('data-clip-gain-db'))<0);
  await undo();
  assert.deepEqual(errors,[]);
  t.diagnostic('Inspector reads '+reads.join(', ')+'. Saved actions '+writes.join(', '));
});
