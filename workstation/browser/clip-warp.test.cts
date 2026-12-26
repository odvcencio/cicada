'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const crypto = require('node:crypto');
const hash = (input: Buffer | string) => crypto.createHash('sha256').update(input).digest('hex');

if (process.argv[2] === '--write-fixture') {
  const file = process.argv[3];
  const wav = Buffer.alloc(44 + 48000 * 4);
  wav.write('RIFF'); wav.writeUInt32LE(wav.length-8, 4); wav.write('WAVEfmt ', 8);
  wav.writeUInt32LE(16,16); wav.writeUInt16LE(1,20); wav.writeUInt16LE(2,22);
  wav.writeUInt32LE(48000,24); wav.writeUInt32LE(192000,28);
  wav.writeUInt16LE(4,32); wav.writeUInt16LE(16,34); wav.write('data',36); wav.writeUInt32LE(wav.length-44,40);
  for (const at of [0,10400,24200,34000]) {
    for (let i=0;i<7100;i++) {
      const v = Math.round(31000 * Math.exp(-i/1870) * Math.cos(i*.09));
      wav.writeInt16LE(v,44+(at+i)*4);
      wav.writeInt16LE(-v,46+(at+i)*4);
    }
  }
  fs.writeFileSync(path.join(path.dirname(file),'test.wav'),wav,{flag:'wx'});
  // The room mic is delayed by 137 frames and hears one extra attack.
  const room=Buffer.from(wav);
  room.fill(0,44);
  wav.copy(room,44+137*4,44,wav.length-137*4);
  room.writeInt16LE(29900,44+44201*4);
  room.writeInt16LE(-29900,46+44201*4);
  fs.writeFileSync(path.join(path.dirname(file),'room.wav'),room,{flag:'wx'});
  // Fit more attacks than Studio draws at once. The last ones should
  // remain editable without sending or saving a partial map.
  const long=Buffer.alloc(44 + 648000 * 4);
  wav.copy(long,0,0,44);
  long.writeUInt32LE(long.length-8,4);
  long.writeUInt32LE(long.length-44,40);
  for(let i=0;i<260;i++){
    const at=1180+i*2400;
    for(let j=0;j<1000;j++){
      const v=Math.round(30000*Math.exp(-j/275)*Math.cos(j*.08));
      long.writeInt16LE(v,44+(at+j)*4);
      long.writeInt16LE(-v,46+(at+j)*4);
    }
  }
  fs.writeFileSync(path.join(path.dirname(file),'long.wav'),long,{flag:'wx'});
  fs.writeFileSync(file,`cicada 2
tempo 120
asset raw "test.wav" { sha256 = "`+hash(wav)+`" format = wav frames = 48000 rate = 48000Hz channels = 2 }
asset longraw "long.wav" { sha256 = "`+hash(long)+`" format = wav frames = 648000 rate = 48000Hz channels = 2 }
clip dense longraw { start = 0frames end = 648000frames fade_out = 27000frames fade_out_shape = smooth }
asset ambience "room.wav" { sha256 = "`+hash(room)+`" format = wav frames = 48000 rate = 48000Hz channels = 2 }
clip dry raw { start = 0frames end = 47999frames fade_in = 30000frames }
clip room ambience { start = 0frames end = 47999frames }
clip pulse raw { start = 0frames end = 48000frames }
track mic audio {}
track far audio {}
arrange {
  tempo @3.1.1 60
  place take mic pulse { at = 0ticks length = 3840ticks }
  place late mic pulse { at = 6720ticks length = 1920ticks offset = 1200frames }
  place bridge mic dense { at = 12000ticks length = 15360ticks }
  place closeup mic dry { at = 28800ticks length = 3840ticks }
  place ambient far room { at = 28800ticks length = 3840ticks }
}
`,{flag:'wx'});
  process.exit(0);
}

test('warp stereo hits, fit beats, save, reopen and undo', {timeout:90000}, async t => {
  const base=process.env.CICADA_STUDIO_URL, file=process.env.CICADA_WARP_SCORE;
  assert.equal(new URL(base).hostname,'127.0.0.1'); assert(path.isAbsolute(file));
  const {chromium}=require(process.env.CICADA_PLAYWRIGHT_MODULE || 'playwright');
  const browser=await chromium.launch({headless:true,executablePath:process.env.CICADA_CHROME_PATH,args:['--no-sandbox','--mute-audio']});
  t.after(()=>browser.close(),{timeout:10000});
  const page=await browser.newPage({viewport:{width:1440,height:1250}});
  page.setDefaultTimeout(13000);
  const evidence=process.env.CICADA_WARP_EVIDENCE;
  const read=()=>fs.readFileSync(file,'utf8'), original=read();
  const capture=async (name:string,node:any)=>{
    if(!evidence) return;
    if(node!==page) await node.evaluate((el:HTMLElement)=>el.scrollIntoView({block:'center'}));
    await node.screenshot({path:path.join(evidence,name+'.png'),animations:'disabled'});
  };
  const open=async (query:string)=>{
    await page.goto(new URL('/studio?tab=arrange&placement=take'+query,base).href);
    await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
  };
  try {
    await open('');
    await page.locator('#placement-take').getByRole('link',{name:'Warp audio'}).click();
    const panel=page.locator('#clip-warp');
    await panel.waitFor();
    const map=panel.locator('input[name=warpMap]').first();
    const scope=panel.locator('[name=warpPlacement]');
    assert.equal(await scope.inputValue(),'take');
    const marker=panel.locator('[data-warp-pin="10400"]');
    const button=(name:string)=>panel.getByRole('button',{name,exact:true});
    assert.equal(await map.inputValue(),'48000:48000');
    await marker.press('ArrowRight');
    assert.equal(await map.inputValue(),'10400:10448,48000:48000');
    await marker.press('Delete');
    assert.equal(await map.inputValue(),'48000:48000');
    const view=panel.locator('[name=warpView]');
    const from=panel.locator('[name=warpFrom]');
    const range=panel.locator('[data-warp-range]');
    const handles=panel.locator('[data-warp-pin]');
    await view.selectOption('0.5 s');
    assert.equal(await handles.count(),1);
    assert.ok(await button('Earlier').isDisabled());
    await button('Later').click();
    assert.equal(Number(await from.inputValue()),.25);
    assert.equal(await range.textContent(),'0.250 – 0.750 s');
    assert.equal(await handles.count(),2);
    const middle=panel.locator('[data-warp-pin="24200"]');
    await middle.press('Shift+ArrowRight');
    assert.equal(await map.inputValue(),'24200:24201,48000:48000');
    const cuts=panel.locator('[name=at_tick]');
    const split=button('Split at attack');
    const splitList=panel.locator('button[name=attack_ticks]');
    const revert=button('Revert draft');
    assert.equal(await cuts.inputValue(),'968');
    assert.ok(await split.isDisabled());
    await revert.click();
    assert.equal(await map.inputValue(),'48000:48000');
    assert.ok(await split.isEnabled());
    await map.fill('10400:1');
    assert.ok(await split.isDisabled());
    await revert.click();
    assert.ok(await revert.isDisabled());
    assert.equal(await map.inputValue(),'48000:48000');
    assert.equal(read(),original);
    await button('Earlier').click();
    assert.equal(Number(await from.inputValue()),0);
    await view.selectOption('Full clip');
    assert.equal(await handles.count(),3);
    assert.equal(await map.inputValue(),'48000:48000');
    const box=await marker.boundingBox();
    await page.mouse.move(box.x+7,box.y+22);
    await page.mouse.down(); await page.mouse.move(box.x+32,box.y+22,{steps:4});await page.mouse.up();
    assert.match(await map.inputValue(),/^10400:1\d{4},/);
    await marker.press('Delete');
    await button('Preview snap').click();
    assert.equal(await map.inputValue(),'10400:12000,24200:24000,34000:36000,48000:48000');
    const wave=panel.locator('.warp-wave');
    const shape=(kind:string)=>wave.locator(kind).getAttribute('d');
    assert.notEqual(await shape('.warp-draft'),await shape('.warp-original'));
    await capture('snap',panel);
    // Double-click at target 18000 after stretching. The source is halfway
    // between pins 10400 and 24200, so the new marker belongs near 17300.
    const box2=await wave.boundingBox();
    await wave.dblclick({position:{x:box2.width*.375,y:58}});
    const pin=wave.locator('.warp-pin:focus');
    const manual=Number(await pin.getAttribute('data-warp-pin'));
    assert.ok(Math.abs(manual-17300)<120);
    const target=Number((await map.inputValue()).split(',')[1].split(':')[1]);
    await pin.press('Shift+ArrowRight');
    assert.ok((await map.inputValue()).includes(manual+':'+(target+1)+','));
    await pin.press('Delete');
    assert.equal(await wave.locator('[data-warp-pin]').count(),3);
    assert.equal(await map.inputValue(),'10400:12000,24200:24000,34000:36000,48000:48000');
    await panel.locator('[name=warpBeats]').fill('2.5');
    await button('Fit length').click();
    const proposed='10400:15000,24200:30000,34000:45000,48000:60000';
    assert.equal(await map.inputValue(),proposed);
    assert.ok(await split.isDisabled());
    // The unwarped reference ends at one second on the same 1.25-second axis.
    assert.equal((await shape('.warp-original')).split('M').length-1,410);
    const preview=async(name:string,frames:number)=>{
      const response=page.waitForResponse((r:any)=>new URL(r.url()).pathname==='/__clip/preview');
      await button(name).click();
      const res=await response;
      assert.equal(res.status(),200,res.ok()?'':await res.text());
      assert.equal(res.headers()['content-type'],'audio/wav');
      // The player consumes a blob. Read the same bytes the decoder gets.
      assert.equal(Number(res.headers()['content-length']),44+8*frames);
      const player=panel.locator('audio');
      await player.waitFor({state:'visible'});
      await page.waitForFunction((n:number)=>{
        const p=document.querySelector<HTMLAudioElement>('#clip-warp audio');
        return p && p.readyState>=2 && Math.abs(p.duration-n/48000)<.001;
      },frames);
      const info=await player.evaluate(async(el:HTMLAudioElement)=>{
        const buffer=await (await fetch(el.currentSrc)).arrayBuffer();
        const bytes=new DataView(buffer);
        return {length:buffer.byteLength,magic:bytes.getUint32(0),dry:bytes.getFloat32(44+10400*8,true),moved:bytes.getFloat32(44+15000*8,true)};
      });
      assert.equal(info.length,44+8*frames);
      assert.equal(info.magic,0x52494646);
      return info;
    };
    const draft=await preview('Hear draft',60000);
    await capture('draft',panel);
    const source=await preview('Hear original',48000);
    assert.ok(source.dry>0.9);
    assert.equal(source.dry,draft.moved);
    await panel.locator('[name=warpFrom]').fill('0.5');
    assert.ok(await panel.locator('audio').isHidden());
    await preview('Hear original',24000);
    assert.equal(read(),original);
    await scope.selectOption({label:'All 2 uses'});
    assert.equal(await scope.inputValue(),'');
    // A click can return while Windows is replacing the score. Observe
    // the actual save, split or Undo response before reading the file.
    const edit=async (control:any,action:string)=>{
      const [response]=await Promise.all([
        page.waitForResponse(r=>r.request().method()==='POST' && new URL(r.url()).pathname==='/__actions/'+action),
        control.click()
      ]);
      assert.ok(response.ok() || response.status()===303,action+' returned HTTP '+response.status());
      return read();
    };
    const undo=()=>edit(page.locator('#undo-form button'),'undo');
    const shared=await edit(button('Save warp'),'clip');
    assert.ok(shared.includes('warp = "'+proposed+'"'));
    await open('&warp=pulse');
    assert.equal(await map.inputValue(),proposed);
    assert.equal(await scope.inputValue(),'take');
    await capture('reopened',panel);
    assert.equal(read(),shared);
    assert.ok(!shared.includes('pulse-2'));
    // A reset can also be local. Keep the map that the later repeat uses.
    const reset=await edit(button('Reset warp'),'clip');
    assert.ok(reset.includes('place take mic pulse-2 '));
    assert.ok(read().includes('place late mic pulse {'));
    assert.ok(read().includes('warp = "'+proposed+'"'));
    await open('&warp=pulse-2');
    assert.equal(await map.inputValue(),'48000:48000');
    assert.equal(await scope.count(),0);
    assert.equal(await undo(),shared);
    await open('&warp=pulse');
    await page.setViewportSize({width:1040,height:820});
    await capture('saved',panel);
    assert.ok(await panel.evaluate((el:HTMLElement)=>el.scrollWidth<=el.clientWidth+1));
    assert.equal(await undo(),original);
    await open('&warp=pulse');
    assert.equal(await panel.locator('[name=at_tick]').inputValue(),'416');
    assert.equal(await splitList.textContent(),'Split at 3 listed attacks');
    const slicedAll=await edit(splitList,'split-placement');
    for (const offset of [10400,24200,34000]) assert.ok(slicedAll.includes('offset = '+offset+'frames'));
    assert.equal((slicedAll.match(/place take-\d+ mic pulse /g)||[]).length,3);
    await open('&warp=pulse');
    assert.equal(await undo(),original);
    await open('&warp=pulse');
    const sliced=await edit(button('Split at attack'),'split-placement');
    assert.ok(sliced.includes('416ticks') && sliced.includes('10400frames'));
    await open('');
    assert.equal(await undo(),original);

    await page.setViewportSize({width:1440,height:1170});
    await page.goto(new URL('/studio?tab=arrange&placement=late&warp=pulse',base).href);
    await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
    assert.equal(Number(await panel.locator('[name=warpBeats]').inputValue()),1.475);
    const ruler=()=>panel.locator('.warp-ruler').getAttribute('d');
    assert.equal(await ruler(),'M25.00 0v100M275.00 0v100M525.00 0v100');
    await panel.locator('[name=warpGrid]').selectOption('1/16');
    assert.ok((await ruler()).includes('M775.00'));
    await panel.locator('[name=warpGrid]').selectOption('1/8');
    await button('Preview snap').click();
    assert.equal(await map.inputValue(),'10400:13200,24200:25200,48000:48000');
    await capture('placement',panel);
    await panel.locator('[name=warpBeats]').fill('1.5');
    await button('Fit length').click();
    const independent='10400:13530,24200:25830,48000:49200';
    assert.equal(await map.inputValue(),independent);
    assert.equal(read(),original);
    assert.equal(await scope.inputValue(),'late');
    const placed=await edit(button('Save warp'),'clip');
    assert.ok(placed.includes('place late mic pulse-2 '));
    assert.ok(read().includes('place take mic pulse {'));
    assert.ok(read().includes('clip pulse raw { start = 0frames end = 48000frames }'));
    assert.ok(read().includes('clip pulse-2 raw { warp = "'+independent+'"'));
    assert.equal(read().split('asset raw ').length,2);
    await page.goto(new URL('/studio?tab=arrange&placement=late&warp=placement%3Alate',base).href);
    await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
    assert.equal(await map.inputValue(),independent);
    assert.equal(await scope.count(),0);
    assert.equal(await undo(),original);

    await page.goto(new URL('/studio?tab=arrange&placement=bridge&warp=dense',base).href);
    await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
    assert.equal(await handles.count(),256);
    // Exercise a densely pinned take without a Playwright round trip per
    // nudge. Count touched controls separately from wall-clock timing.
    const dense=await panel.evaluate((root:HTMLElement)=>{
      const field=root.querySelector<HTMLInputElement>('input[name=warpMap]')!;
      const pins=Array.from({length:256},(_,i)=>1180+i*2400);
      field.value=pins.map(v=>v+':'+v).join(',')+',648000:648000';
      field.dispatchEvent(new Event('change',{bubbles:true}));
      const source=pins[127], node=root.querySelector<HTMLElement>('[data-warp-pin="'+source+'"]')!;
      node.focus();
      const observer=new MutationObserver(()=>{});
      observer.observe(root,{subtree:true,attributes:true,attributeFilter:['title','style','aria-pressed']});
      const times:number[]=[];
      let otherPins=0;
      for(let i=0;i<24;i++){
        const start=performance.now();
        node.dispatchEvent(new KeyboardEvent('keydown',{bubbles:true,cancelable:true,shiftKey:true,key:i%2?'ArrowLeft':'ArrowRight'}));
        times.push(performance.now()-start);
        const pos=source+(i%2?0:1);
        if(!field.value.includes(source+':'+pos+',')||!node.title.includes('→ '+pos)||document.activeElement!==node)
          throw Error('The dense marker lost its mapped frame or focus');
        for(const m of observer.takeRecords()) {
          if(m.target!==node && (m.target as HTMLElement).hasAttribute('data-warp-pin'))otherPins++;
        }
      }
      observer.disconnect();
      times.sort((a,b)=>a-b);
      return {median:times[12],p95:times[22],otherPins};
    });
    t.diagnostic('256 markers, 24 nudges in the browser '+JSON.stringify(dense));
    assert.equal(dense.otherPins,0,'a nudge rewrote unchanged markers');
    await revert.click();
    assert.equal(await map.inputValue(),'648000:648000');
    assert.equal(read(),original);
    // Observe the actual audio node scheduling and stereo planes through
    // the old eight-second boundary, not just the length of the response.
    await page.evaluate(()=>{
      const proto=AudioBufferSourceNode.prototype, start=proto.start;
      const blocks:any[]=[];
      (window as any).previewBlocks=blocks;
      let clicked=performance.now();
      document.addEventListener('click',(ev:MouseEvent)=>{
        if((ev.target as HTMLElement)?.closest('[data-warp-listen],[data-warp-original]'))clicked=performance.now();
      },true);
      proto.start=function(when=0,offset=0,duration?:number){
        const buf=this.buffer;
        if(buf && buf.numberOfChannels===2){
          const l=buf.getChannelData(0),r=buf.getChannelData(1);
          let peak=0,residual=0;
          for(let j=0;j<l.length;j++){
            peak=Math.max(peak,Math.abs(l[j]));
            residual=Math.max(residual,Math.abs(l[j]+r[j]));
          }
          blocks.push({when,startMs:performance.now()-clicked,ahead:when-this.context.currentTime,frames:l.length,rate:buf.sampleRate,peak,residual});
        }
        if(duration===undefined)return start.call(this,when,offset);
        return start.call(this,when,offset,duration);
      };
    });
    const stream=panel.locator('[data-warp-stream]');
    const seek=stream.locator('[data-warp-seek]');
    const elapsed=(n:number)=>page.waitForFunction((n:number)=>{
      const el=document.querySelector<HTMLInputElement>('#clip-warp [data-warp-seek]');
      return el && el.valueAsNumber>=n;
    },n);
    const res=page.waitForResponse((r:any)=>new URL(r.url()).pathname==='/__clip/preview');
    await button('Hear draft').click();
    assert.equal(Number((await res).headers()['content-length']),44+8*648000);
    await stream.waitFor({state:'visible'});
    await elapsed(12000);
    assert.ok(await panel.locator('audio').isHidden());
    await button('Pause').click();
    await button('Resume').waitFor();
    // Two update intervals allow the audio clock to settle after suspend.
    await page.waitForTimeout(250);
    const paused=await seek.inputValue();
    await page.waitForTimeout(260);
    assert.equal(await seek.inputValue(),paused);
    await capture('stream',panel);
    await button('Resume').click();
    await elapsed(400000);
    const blocks=await page.evaluate(()=>(window as any).previewBlocks);
    assert.ok(blocks.length>=34);
    t.diagnostic('first preview block '+JSON.stringify({frames:blocks[0].frames,issuedMs:blocks[0].startMs,leadMs:1000*blocks[0].ahead}));
    assert.ok(blocks[0].ahead<=.025,'first preview block adds excess scheduling latency');
    assert.ok(blocks.every((b:any,i:number)=>b.rate===48000 && b.frames===(i<3?4096:12000) && b.residual===0 && b.peak>.91));
    assert.ok(Math.max(...blocks.map((b:any)=>b.ahead))<1.1);
    for(let i=1;i<blocks.length;i++)assert.ok(Math.abs(blocks[i].when-blocks[i-1].when-blocks[i-1].frames/blocks[i-1].rate)<1e-6,'preview clock gap');
    const afterSeek=page.waitForResponse((r:any)=>new URL(r.url()).pathname==='/__clip/preview');
    await seek.fill('555123');
    const reply=await afterSeek;
    assert.equal(reply.request().postDataJSON().from_playback_frame,555123);
    assert.equal(Number(reply.headers()['content-length']),44+8*(648000-555123));
    await elapsed(570000);
    const resumed=await page.evaluate(()=>(window as any).previewBlocks);
    assert.ok(resumed.length>blocks.length);
    const start=resumed.find((b:any,i:number)=>i>=blocks.length && b.frames===4096);
    assert.ok(start && start.ahead<=.025,'seek did not use fast start');
    await button('Stop').click();
    await stream.waitFor({state:'hidden'});
    await button('Hear original').click();
    await stream.waitFor({state:'visible'});
    await from.fill('1.5');
    await stream.waitFor({state:'hidden'});
    await from.fill('0');
    assert.equal(read(),original);
    const choices=cuts.locator('option[data-cut-source]');
    assert.equal(await choices.count(),256);
    assert.equal(await splitList.textContent(),'Split at 256 listed attacks');
    const late=panel.locator('[data-warp-pin="620380"]');
    assert.equal(await late.count(),0);
    await from.fill('12.75');
    await from.press('Tab');
    await view.selectOption('0.5 s');
    assert.equal(await range.textContent(),'12.750 – 13.250 s');
    // The final attack can move, but slicing it would restart a fade.
    assert.equal(await handles.count(),5);
    assert.equal(await choices.count(),4);
    assert.equal(await splitList.textContent(),'Split at 4 listed attacks');
    assert.equal(await cuts.locator('[data-cut-source="622780"]').count(),0);
    await late.press('Shift+ArrowRight');
    assert.equal(await map.inputValue(),'620380:620381,648000:648000');
    assert.equal(await cuts.inputValue(),'24407');
    assert.ok(await split.isDisabled());
    assert.ok(await splitList.isDisabled());
    await capture('zoom',panel);
    await view.selectOption('Full clip');
    assert.equal(await handles.count(),256);
    assert.equal(await late.getAttribute('aria-pressed'),'true');
    await late.press('Delete');
    assert.equal(await map.inputValue(),'648000:648000');
    await view.selectOption('0.1 s');
    await from.fill('13.3');
    await from.press('Tab');
    assert.equal(await choices.count(),0);
    assert.ok(await splitList.isHidden());
    assert.ok(await split.isDisabled());
    assert.equal(read(),original);

    // Each mic has its own placement and source. A canceled group must
    // leave the original waveform, editor scope and score intact.
    const openGroup=async (id:string)=>{
      await page.goto(new URL('/studio?tab=arrange&placement='+id+'&warp=placement%3A'+id,base).href);
      await page.locator('#studio-shell[data-shell-actions=ready]').waitFor();
      await panel.waitFor();
    };
    await openGroup('closeup');
    const monitor=panel.locator('[data-warp-monitor]');
    const peer=(name:string)=>panel.locator('[data-warp-peer][value="'+name+'"]');
    const extra=panel.locator('[data-warp-pin="44201"]');
    const dryWave=await shape('.warp-original');
    assert.equal(await scope.inputValue(),'closeup');
    assert.equal(await extra.count(),0);
    await peer('ambient').check();
    await scope.selectOption('');
    assert.ok(await peer('room').isVisible());
    assert.ok(!await peer('ambient').isChecked());
    await peer('room').check();
    await extra.waitFor();
    assert.notEqual(await shape('.warp-original'),dryWave);
    assert.equal(await panel.locator('[name=warpLink]').inputValue(),'room');
    await revert.click();
    assert.equal(await shape('.warp-original'),dryWave);
    assert.equal(await extra.count(),0);
    assert.ok(await monitor.isHidden());
    await scope.selectOption('closeup');
    await page.route('**/__clip/overview?*',async (route:any)=>{
      const response=await route.fetch();
      const data=await response.json();
      await route.fulfill({response,json:{...data,revision:'stale'}});
    },{times:1});
    await peer('ambient').check();
    await panel.getByText(/Refresh Studio to use the saved recordings/).waitFor();
    assert.ok(!await peer('ambient').isChecked());
    assert.equal(await panel.locator('[name=warpLink]').inputValue(),'');
    assert.equal(await extra.count(),0);
    await peer('ambient').check();
    await extra.waitFor();
    assert.ok(await split.isDisabled());
    assert.equal(await monitor.inputValue(),'');
    await panel.locator('[name=warpGrid]').selectOption('1/32');
    await button('Preview snap').click();
    assert.match(await map.inputValue(),/44201:42000/);
    await map.fill('47999:95998');
    await map.press('Tab');
    const groupPreview=async (solo:string,privateDraft:boolean)=>{
      await monitor.selectOption(solo);
      const [response]=await Promise.all([
        page.waitForResponse((r:any)=>new URL(r.url()).pathname==='/__clip/preview'),
        button('Hear draft').click()
      ]);
      const input=response.request().postDataJSON();
      assert.equal(response.status(),200,response.ok()?'':await response.text());
      if(privateDraft){
        assert.equal(input.placement,'closeup');
        assert.deepEqual(input.link,['ambient']);
        assert.ok(input.independent);
      }else{
        assert.ok(!input.independent && !input.link);
      }
      if(solo) assert.equal(input.solo,solo); else assert.equal(input.mix,true);
      // Chrome can drop a fetch body after the player takes the blob.
      // Inspect the source the audio element actually opened.
      const player=panel.locator('audio');
      await player.waitFor({state:'visible'});
      await page.waitForFunction(()=>{
        const p=document.querySelector<HTMLAudioElement>('#clip-warp audio');
        return p && p.currentSrc===p.src && p.readyState>=2 && Math.abs(p.duration-95998/48000)<.001;
      });
      const data=await player.evaluate(async (el:HTMLAudioElement)=>{
        const blob=await (await fetch(el.currentSrc)).blob();
        return new Promise<string>((resolve,reject)=>{
          const reader=new FileReader();
          reader.onload=()=>resolve(String(reader.result).split(',')[1]);
          reader.onerror=()=>reject(reader.error);
          reader.readAsDataURL(blob);
        });
      });
      const bytes=Buffer.from(data,'base64');
      assert.equal(bytes.length,44+95998*8);
      return bytes;
    };
    const a=await groupPreview('closeup',true);
    const b=await groupPreview('ambient',true);
    const mix=await groupPreview('',true);
    for(let i=44;i<mix.length;i+=4){
      assert.equal(mix.readFloatLE(i),Math.fround((a.readFloatLE(i)+b.readFloatLE(i))*.5));
    }
    assert.ok(a.readFloatLE(44+20800*8)>.9);
    assert.ok(b.readFloatLE(44+20937*8)>.9);
    assert.ok(b.readFloatLE(44+88402*8)>.9);
    assert.equal(read(),original);
    await capture('group-draft',panel);
    const linked=await edit(button('Link and save'),'clip');
    assert.ok(linked.includes('place closeup mic dry-2 '));
    assert.ok(linked.includes('place ambient far room-2 '));
    assert.equal(linked.split('warp_guide = "dry-2"').length,3);
    assert.equal(linked.split('warp = "47999:95998"').length,2);
    await openGroup('ambient');
    assert.equal(await scope.count(),0);
    assert.equal(await map.inputValue(),'47999:95998');
    assert.ok((await panel.locator('[data-warp-saved]').innerText()).includes('dry-2'));
    const savedMix=await groupPreview('',false);
    assert.equal(hash(mix),hash(savedMix));
    await capture('group-saved',panel);
    const splitScope=panel.locator('[name=linked]');
    assert.equal(await splitScope.inputValue(),'1');
    const earlyCut=cuts.locator('[data-cut-source="10400"]');
    assert.equal(await earlyCut.count(),0,'cut would restart the guide fade');
    await splitScope.selectOption('');
    assert.equal(await earlyCut.count(),1);
    await cuts.selectOption('29216');
    await splitScope.selectOption('1');
    assert.equal(await earlyCut.count(),0);
    assert.equal(await cuts.inputValue(),'29768');
    const groupCount=await choices.count();
    assert.ok(groupCount>=2);
    assert.equal(await splitList.textContent(),'Split at '+groupCount+' listed attacks');
    const linkedSlices=await edit(splitList,'split-placement');
    for (const place of ['ambient','closeup']) {
      assert.equal(linkedSlices.split('place '+place+'-').length-1,groupCount);
    }
    await openGroup('ambient');
    assert.equal(await undo(),linked);
    await openGroup('ambient');
    const slicedGroup=await edit(split,'split-placement');
    assert.ok(slicedGroup.includes('place ambient-2 far room-2 '));
    assert.ok(slicedGroup.includes('place closeup-2 mic dry-2 '));
    assert.equal(slicedGroup.split('offset = 48400frames').length,3);
    await openGroup('ambient');
    assert.equal(await undo(),linked);
    await openGroup('ambient');
    await extra.press('Shift+ArrowLeft');
    const modified=await map.inputValue();
    assert.equal(modified,'44201:88401,47999:95998');
    const updated=await edit(button('Save group'),'clip');
    assert.equal(updated.split('warp = "'+modified+'"').length,2);
    await openGroup('closeup');
    assert.equal(await map.inputValue(),modified);
    const unlinked=await edit(button('Unlink'),'clip');
    assert.ok(!unlinked.includes('warp_guide'));
    assert.equal(unlinked.split('warp = "'+modified+'"').length,3);
    await openGroup('ambient');
    assert.equal(await undo(),updated);
    await openGroup('closeup');
    assert.equal(await undo(),linked);
    await openGroup('ambient');
    assert.equal(await undo(),original);
  } catch (err) {
    console.log(page.url(),(await page.locator('body').innerText()).split('\n').filter((line:string)=>/warp|error|refus|invalid|failed/i.test(line)).slice(0,16));
    await capture('failure',page);
    throw err;
  }
});
