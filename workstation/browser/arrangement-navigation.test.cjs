/* View-only navigation, native null transport, and draft preservation.
 * Use a disposable fixture written by placements.test.cjs --write-fixture.
 * CICADA_STUDIO_URL, CICADA_PLAYWRIGHT_MODULE, CICADA_CHROME_PATH;
 * CICADA_ARRANGEMENT_PROOF_DIR optionally retains screenshots/report. */
'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const {createRequire} = require('node:module');
const test = require('node:test');
const playwright = () => process.env.CICADA_PLAYWRIGHT_MODULE
  ? createRequire(path.resolve(process.env.CICADA_PLAYWRIGHT_MODULE, 'package.json'))('playwright') : require('playwright');
async function until(fn, message) {
  const end = Date.now()+15000;
  while (Date.now()<end) { if(await fn())return; await new Promise(r=>setTimeout(r,40)); }
  assert.fail(message);
}
test('arranging zooms, reveals and follows playback without editing the song', {timeout:120000}, async()=>{
 const base=process.env.CICADA_STUDIO_URL;
 assert.ok(base && ['127.0.0.1','localhost','[::1]'].includes(new URL(base).hostname));
 const browser=await playwright().chromium.launch({headless:true, executablePath:process.env.CICADA_CHROME_PATH,args:['--no-sandbox']});
 const context=await browser.newContext({viewport:{width:1440,height:1000}});
 const page=await context.newPage(); page.setDefaultTimeout(15000);
 const errors=[], posts=[], checks=[], nonGet=[];
 page.on('pageerror',e=>errors.push(e.message));
 // The Code lens asks for an analysis of the score in the background (a POST that changes nothing); it is not a request of the view.
 page.on('request',r=>{if(r.method()!=='GET' && new URL(r.url()).pathname!=='/__code/analysis')nonGet.push(r.url()); if(r.method()==='POST' && new URL(r.url()).pathname.startsWith('/__actions/'))posts.push(new URL(r.url()).pathname)});
 const state=async()=>(await page.request.get(base+'/api/state')).json();
 const transport=async()=>(await page.request.get(base+'/api/transport')).json();
 const ready=async()=>page.locator('[data-placement-navigation-ready]').waitFor();
 const scroller=page.locator('.placement-scroll');
 const width=()=>page.locator('.placement-timeline').evaluate(el=>el.getBoundingClientRect().width);
 const zoom=page.getByLabel('Timeline zoom',{exact:true});
 const follow=page.locator('[name=placementFollow]');
 try {
  await page.goto(base+'/studio?placement=far-home'); await ready();
  const before=await state(); assert.ok(before.source.includes('cicada-placement-test: disposable fixture'));
  // The corner above the track rail must lay its label out in the rail's text column; in the 6 px colour column it wraps one letter to a line (issue 400).
  assert.ok(await page.locator('.placement-playhead + .placement-row > .placement-track small').evaluate(el=>el.getBoundingClientRect().width>20 && el.getBoundingClientRect().height<24),'the rail corner label is squeezed');
  // The track label column's width comes from the stylesheet; zoom scales only the bars.
  const label=await page.locator('.placement-timeline').evaluate(el=>el.querySelector('.placement-track')?.getBoundingClientRect().width||parseFloat(getComputedStyle(el).getPropertyValue('--placement-label-width'))||112);
  const initial=await width();
  for(const [value,multiple] of [['96',2],['192',4],['384',8],['48',1]]){
   await zoom.selectOption(value); await until(async()=>Math.abs((await width())-(label+(initial-label)*multiple))<1,'zoom scale incorrect');
  }
  await zoom.selectOption('192');
  const viewRequests=nonGet.length, viewRevision=(await state()).revision;
  const box=await scroller.boundingBox(), pointerX=box.x+label+100;
  const tickAtPointer=()=>scroller.evaluate((el,x)=>{const world=el.querySelector('.placement-timeline'), rail=world.querySelector('.placement-track').getBoundingClientRect().width; return (x-el.getBoundingClientRect().left-rail+el.scrollLeft)/(world.getBoundingClientRect().width-rail);},pointerX);
  await page.mouse.move(pointerX,box.y+100); const anchor=await tickAtPointer();
  await page.keyboard.down('Control'); await page.mouse.wheel(0,-120); await page.keyboard.up('Control');
  await until(async()=>await zoom.inputValue()==='384','wheel zoom did not apply');
  assert.ok(Math.abs((await tickAtPointer())-anchor)*(await width()-label)<=1);
  assert.deepEqual(nonGet.slice(viewRequests),[],'zooming sent a request'); assert.equal((await state()).revision,viewRevision);
  await zoom.selectOption('192');
  await page.getByRole('button',{name:'Show selected',exact:true}).click();
  await until(async()=>(await scroller.evaluate(el=>el.scrollLeft))>2500,'late placement was not revealed');
  const selected=page.locator('[data-placement-block="far-home"]');
  const bounds=await selected.boundingBox(), scrollBounds=await scroller.boundingBox();
  assert.ok(bounds.x>=scrollBounds.x+label && bounds.x<scrollBounds.x+scrollBounds.width);
  checks.push('1×/2×/4×/8× zoom and late-placement reveal');

  await follow.check(); await page.getByRole('button',{name:'Show selected',exact:true}).click(); assert.equal(await follow.isChecked(),false);
  await page.getByRole('button',{name:'Fit song',exact:true}).click();
  await until(async()=>await zoom.inputValue()==='fit' && await scroller.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'Fit song overflows');
  assert.equal((await state()).revision,before.revision); assert.equal((await state()).source,before.source);
  assert.deepEqual(posts,[]);
  await selected.locator('.placement-select').focus();
  await until(()=>page.evaluate(()=>window.__gosx.commands.available('edit.duplicate')),'view changes were counted as unsaved song work');
  checks.push('Fit song shows all bars without a score write or blocking placement commands');

  await page.getByRole('button',{name:'Zoom to clip',exact:true}).click();
  const clipView=await selected.evaluate(block=>{
    const scroll=block.closest('.placement-scroll'), rail=scroll.querySelector('.placement-track').getBoundingClientRect();
    const clip=block.getBoundingClientRect(), end=scroll.getBoundingClientRect().right;
    return {start:clip.left,end:clip.right,rail:rail.right,edge:end,share:clip.width/(end-rail.right)};
  });
  assert.ok(clipView.start>=clipView.rail-1 && clipView.end<=clipView.edge+1 && clipView.share>.45);
  assert.deepEqual(posts,[]); assert.equal((await state()).revision,before.revision);
  checks.push('Zoom to clip frames both edges of the selected late placement without writing');

  const cue=page.getByRole('button',{name:'Loop current from @5.1.1 to @9.1.1',exact:true});
  await cue.focus(); await page.keyboard.press('Enter');
  const band=page.locator('.placement-loop-range');
  await until(async()=>{
    const target=(await transport()).listening;
    return target?.kind==='section' && target.startTick===15360 && target.endTick===30720 &&
      await cue.getAttribute('aria-current')==='true' && await band.isVisible();
  },'ruler did not show the native section loop');
  assert.equal(await page.locator('.session-listening [name=section]').inputValue(),'current');
  await page.getByRole('button',{name:'Stop listening',exact:true}).click();
  await until(async()=>!(await transport()).listening && !await band.isVisible() && await cue.getAttribute('aria-current')===null,'stopped loop still marked');
  assert.equal((await state()).source,before.source);
  checks.push('keyboard section loop, active range, picker and Stop agree with native transport');

  const editor=page.getByRole('textbox',{name:'Cicada score',exact:true});
  const draft='// arrangement navigation draft\n'+await editor.inputValue(); await editor.fill(draft);
  await zoom.selectOption('96'); await follow.check();
  await page.getByRole('tab',{name:'Session',exact:true}).click();
  await page.getByRole('tab',{name:'Arrange',exact:true}).click(); await ready();
  assert.equal(await zoom.inputValue(),'96'); assert.equal(await follow.isChecked(),true); assert.equal(await editor.inputValue(),draft);
  await follow.uncheck();
  await page.setViewportSize({width:390,height:844});
  await page.getByRole('link',{name:'View',exact:true}).click();
  await page.getByRole('button',{name:'Fit song',exact:true}).click();
  await until(async()=>await scroller.evaluate(el=>el.scrollWidth<=el.clientWidth+1),'phone Fit song overflows');
  assert.ok(await zoom.isVisible()); assert.ok(await follow.isVisible());
  assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
  const proof=process.env.CICADA_ARRANGEMENT_PROOF_DIR;
  if(proof){fs.mkdirSync(proof,{recursive:true});await page.screenshot({path:path.join(proof,'arrangement-navigation-390.png')})}
  checks.push('draft/zoom/follow survive tabs; phone controls and Fit song remain reachable');

  await page.setViewportSize({width:1440,height:1000});
  await zoom.selectOption('384'); await follow.check();
  await page.getByRole('button',{name:'Play',exact:true}).first().click();
  const line=page.locator('[data-placement-playhead]');
  await until(async()=>Number(await line.getAttribute('data-playhead-tick'))>1400,'native playhead did not move');
  await until(async()=>(await scroller.evaluate(el=>el.scrollLeft))>0,'Follow did not scroll');
  const first=Number(await line.getAttribute('data-playhead-tick'));
  await until(async()=>Number(await line.getAttribute('data-playhead-tick'))>first+240,'playhead did not advance');
  const beforeScrollRequests=nonGet.length, beforeScrollRevision=(await state()).revision;
  await scroller.hover(); await page.mouse.wheel(250,0); await until(async()=>await follow.getAttribute('data-follow-paused')!==null,'manual scroll did not pause Follow');
  assert.equal(await follow.isChecked(),true); assert.equal(nonGet.length,beforeScrollRequests); assert.equal((await state()).revision,beforeScrollRevision);
  assert.equal(await page.getByRole('checkbox',{name:'Follow (paused)',exact:true}).count(),1);
  await follow.click();
  await until(async()=>await follow.getAttribute('data-follow-paused')===null,'one click did not resume Follow');
  assert.equal(await page.getByRole('checkbox',{name:'Follow song',exact:true}).count(),1);
  await scroller.hover(); await page.mouse.wheel(250,0);
  await until(async()=>await follow.getAttribute('data-follow-paused')!==null,'manual scroll did not pause Follow again');
  await page.getByRole('button',{name:'Pause',exact:true}).first().click();
  await until(async()=>!(await transport()).playing,'Pause did not settle');
  await new Promise(r=>setTimeout(r,400)); const paused=await line.getAttribute('data-playhead-tick');
  await new Promise(r=>setTimeout(r,300)); assert.equal(await line.getAttribute('data-playhead-tick'),paused);
  await page.getByRole('button',{name:'Play',exact:true}).first().click();
  await until(async()=>await follow.getAttribute('data-follow-paused')===null,'restarting playback did not resume Follow');
  await page.getByRole('button',{name:'Pause',exact:true}).first().click();
  await until(async()=>!(await transport()).playing,'second Pause did not settle');
  await page.getByRole('button',{name:'Return to start',exact:true}).first().click();
  await until(async()=>Number(await line.getAttribute('data-playhead-tick'))===0,'Home did not reset the playhead');
  checks.push('native playhead advances, Follow scrolls, manual scroll pauses it, Pause and Home settle');

  await page.getByRole('button',{name:'Fit song',exact:true}).click();
  await until(async()=>(await page.locator('[data-gosx-live-bind=bar]').first().innerText())==='1' && (await page.locator('[data-gosx-live-bind=step]').first().innerText())==='1','toolbar position did not settle after Home');
  if(proof)await page.screenshot({path:path.join(proof,'arrangement-navigation-1440.png')});
  assert.equal(await editor.inputValue(),draft); assert.equal((await state()).revision,before.revision); assert.equal((await state()).source,before.source);
  assert.ok(posts.every(p=>['/__actions/transport','/__actions/source-checkpoint','/__actions/note-checkpoint'].includes(p)),'view controls issued a write: '+posts.join(','));
  assert.deepEqual(errors,[]);
  if(proof)fs.writeFileSync(path.join(proof,'arrangement-navigation.json'),JSON.stringify({checks,posts,errors,revision:before.revision},null,2)+'\n');
 }catch(error){
  console.log('navigation failure state',await page.locator('[data-placement-navigation]').evaluate(el=>({zoom:el.querySelector('[name=placementZoom]').value,selected:[...el.querySelectorAll('[data-placement-selected=true]')].map(b=>b.dataset.placementBlock),scroll:el.querySelector('.placement-scroll').scrollLeft,width:el.querySelector('.placement-timeline').getBoundingClientRect().width})));
  if(process.env.CICADA_ARRANGEMENT_PROOF_DIR)await page.screenshot({path:path.join(process.env.CICADA_ARRANGEMENT_PROOF_DIR,'failure.png')});throw error;
 }finally{await browser.close()}
});
