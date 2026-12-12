'use strict';
// CIC-08 promotion integration fixture: worklet adapter (capture.js) ->
// capture worker persistence (capture-worker.js) -> recovery. Covers an
// unchanged stopped-score reload (promotion before `begin`) staying complete,
// while a mid-take promotion and a lost/gap quantum stay incomplete.
const {test}=require('node:test');
const assert=require('node:assert/strict');
const fs=require('node:fs');
const vm=require('node:vm');
const {OPFSStore,CaptureWriter}=require('./capture-worker.js');
const metadata={channels:1,sampleRate:48000};
const inputs=[[new Float32Array(128).fill(.25)]];

function fakeOPFS() {
  const files=new Map();
  function dir(prefix='') {
    return {
      async getDirectoryHandle(name){return dir(prefix+name+'/');},
      async getFileHandle(name,opts){
        const key=prefix+name;
        if(!files.has(key)) { if(!opts.create) throw new Error('not found');files.set(key,new Uint8Array()); }
        return {
          async createWritable(){return {async write(value){files.set(key,new TextEncoder().encode(value));},async close(){}};},
          async getFile(){return new Blob([files.get(key)]);},
          async createSyncAccessHandle(){
            let staging=files.get(key).slice();
            return {
              write(bytes,{at}){
                const size=Math.max(staging.length,at+bytes.length),next=new Uint8Array(size);
                next.set(staging);next.set(bytes,at);staging=next;return bytes.length;
              },
              flush(){files.set(key,staging.slice());},close(){}
            };
          }
        };
      }
    };
  }
  return {storage:{async getDirectory(){return dir();}},files};
}
function adapterHarness() {
  const context={};vm.createContext(context);
  vm.runInContext(fs.readFileSync(__dirname+'/capture.js','utf8'),context);
  const writes=[],controls=[];
  const port={postMessage(p){writes.push(structuredClone(p));}};
  const control={postMessage(p){controls.push(structuredClone(p));}};
  const adapter=new context.CicadaCapture({port,channels:1,epoch:2},48000,control);
  return {adapter,writes,controls};
}
// Replay the adapter's packets/end through the real CaptureWriter, then
// reopen and recover exactly as a reloaded take would be (HOSTS-02 path).
async function persistAndRecover(id,writes) {
  const fake=fakeOPFS();
  const store=await OPFSStore.open(fake.storage,id,metadata),writer=new CaptureWriter(store);
  let summary;
  for(const packet of writes) {
    if(packet.t==='pcm') await writer.append(packet);
    else if(packet.t==='end') summary=await writer.finish(packet.gapFrames);
  }
  assert.ok(summary,'adapter must end the take');
  const take=await (await OPFSStore.open(fake.storage,id,null,true)).recover();
  return {summary,take};
}

test('CIC-08 arm, reload unchanged stopped score, record, stop, recover: complete',async()=>{
  const {adapter,writes}=adapterHarness();
  // Stopped-engine promotion (processor.js promote() bumps engineEpoch)
  // after arming but before `begin`: the empty revision bypasses the
  // client's early return, so this is the ordinary accompanied path.
  adapter.engineEpoch++;
  adapter.receive({op:'begin',countInFrames:0,packetFrames:2048});
  adapter.process(inputs,128,0,120000,false);
  adapter.process(inputs,128,128,120000,false);
  adapter.receive({op:'stop'});
  adapter.process(inputs,128,256,120000,false);
  const packets=writes.filter(w=>w.t==='pcm');
  assert.ok(packets.length>=1);
  for(const p of packets){ assert.equal(p.timing.Flags,0); assert.equal(p.timing.GapFrames,0); }
  assert.equal(writes.at(-1).gapFrames,0);
  const {summary,take}=await persistAndRecover('clean-after-promotion',writes);
  assert.equal(summary.incomplete,false);
  assert.equal(take.incomplete,false);
  assert.equal(take.rawFrames,256);
  assert.equal(take.blocks.every(b=>!b.timing.Flags&&!b.timing.GapFrames),true);
});

test('CIC-08 mid-take promotion is still reported incomplete after recovery',async()=>{
  const {adapter,writes}=adapterHarness();
  adapter.receive({op:'begin',countInFrames:0,packetFrames:2048});
  adapter.process(inputs,128,0,120000,true);
  adapter.engineEpoch++; // promotion during recording
  adapter.process(inputs,128,128,120000,true);
  adapter.receive({op:'stop'});
  adapter.process(inputs,128,256,120000,false);
  const packets=writes.filter(w=>w.t==='pcm');
  assert.equal(packets.length,2);
  assert.equal(packets[0].timing.Flags,0);
  assert.ok(packets[1].timing.Flags&1,'mid-take epoch change must flag discontinuity');
  const {summary,take}=await persistAndRecover('mid-take-promotion',writes);
  assert.equal(summary.incomplete,true);
  assert.equal(take.incomplete,true);
});

test('CIC-08 lost packet/gap quantum during recording is incomplete after recovery',async()=>{
  const {adapter,writes}=adapterHarness();
  adapter.receive({op:'begin',countInFrames:0,packetFrames:2048});
  adapter.process(inputs,128,0,120000,true);
  adapter.process([],128,128,120000,true); // lost quantum: no input this period
  adapter.process(inputs,128,256,120000,true);
  adapter.receive({op:'stop'});
  adapter.process(inputs,128,384,120000,false);
  const packets=writes.filter(w=>w.t==='pcm');
  assert.ok(packets.some(p=>p.timing.GapFrames>0||p.timing.Flags),'real gap must be flagged');
  const {summary,take}=await persistAndRecover('lost-packet',writes);
  assert.equal(summary.incomplete,true);
  assert.equal(take.incomplete,true);
  assert.ok(take.rawFrames>256,'gap frames are accounted in the recovered take');
});
