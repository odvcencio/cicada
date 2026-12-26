// Cicada's GoSX CodeIntelligence provider. The native editor owns text,
// input methods, selection, history, wrapping, line numbers and scrolling.
// Only the syntax layer is windowed. Uncolored prefix and suffix text keep
// the full document's layout and UTF-16 offsets intact.
type ScoreRanges = { ranges: number[], captures: string[], hasErrors: boolean };

function lineStarts(text:string): number[] {
  const starts=[0];
  for(let i=text.indexOf('\n'); i!==-1; i=text.indexOf('\n',i+1)) starts.push(i+1);
  return starts;
}

function firstRange(ranges:number[], offset:number): number {
  let lo=0, hi=ranges.length/3;
  while(lo<hi){
    const mid=(lo+hi)>>>1;
    if(ranges[3*mid+1]<=offset) lo=mid+1;
    else hi=mid;
  }
  return lo*3;
}

function paintLayer(target:HTMLElement, text:string, analysis:ScoreRanges, start:number, end:number) {
  const {captures,ranges}=analysis;
  const classes=captures.map(name=>'syntax-'+name.toLowerCase().replace(/[^a-z0-9_-]+/g,'-'));
  const layer=document.createDocumentFragment();
  let cursor=0;
  for(let i=firstRange(ranges,start); i<ranges.length && ranges[i]<end; i+=3){
    const from=ranges[i], to=ranges[i+1];
    if(from>cursor) layer.append(text.slice(cursor,from));
    const token=document.createElement('span');
    token.className=classes[ranges[i+2]];
    token.textContent=text.slice(from,to);
    layer.appendChild(token);
    cursor=to;
  }
  layer.append(text.slice(cursor)+'\n');
  target.replaceChildren(layer);
}

// A single authored line can wrap over hundreds of visual rows. If the
// gutter window still contains thousands of tokens, bisect their actual
// positions on an uncolored text node. Tabs, emoji and soft wrapping make
// any fixed characters-per-line estimate unreliable.
function wrappedWindow(layer:HTMLElement, ranges:number[], from:number, to:number, top:number, bottom:number, length:number) {
  const point=document.createRange();
  const offset=(y:number)=>{
    let lo=from/3, hi=to/3;
    while(lo<hi){
      const mid=(lo+hi)>>>1;
      point.setStart(layer.firstChild!,ranges[3*mid]);
      point.collapse(true);
      if(point.getBoundingClientRect().top<y) lo=mid+1;
      else hi=mid;
    }
    return ranges[3*lo] ?? length;
  };
  const start=offset(top);
  // Keep the preceding token in case it crosses the first visible row.
  const prev=firstRange(ranges,start)-3;
  return [prev>=0 ? ranges[prev] : 0,offset(bottom)];
}

function mountScore(form:HTMLFormElement, input:HTMLTextAreaElement, layer:HTMLElement) {
  const endpoint=new URL(form.dataset.codeIntelligenceServer!,location.href);
  endpoint.searchParams.set('format','utf16-v1');
  endpoint.searchParams.set('offsets','relative');
  let text=input.value, generation=0, timer=0, frame=0;
  let request:AbortController | undefined;
  let analysis:ScoreRanges | undefined;
  let starts:number[]=[];
  let first=0, last=0, visible=false, composing=false;
  let painted:ChildNode | null=null;
  const lifetime=new AbortController();
  const options={signal:lifetime.signal};
  const overlay=layer.closest<HTMLElement>('.editor-highlight-layer');
  const colorStatus=()=>document.getElementById('score-color-status');

  // The external layer does no layout while hidden. Restore the scroll
  // position from the live field after it has the correct document height.
  function showOverlay(){
    if(!overlay?.hidden) return;
    overlay.hidden=false;
    overlay.scrollTop=input.scrollTop;
    overlay.scrollLeft=input.scrollLeft;
  }

  // The gutter maps visual rows to authored lines even with soft wraps,
  // wide glyphs and tabs. Only consult it when a viewport leaves the cache.
  function paint() {
    frame=0;
    if(!analysis || !visible || !input.isConnected || input.value!==text) return;
    const gutter=document.getElementById('editor-line-numbers')?.children;
    if(analysis.ranges.length<2400 || !gutter?.length){
      if(painted && painted===layer.lastChild) return;
      paintLayer(layer,text,analysis,0,text.length);
    } else {
      const height=parseFloat(getComputedStyle(input).lineHeight) || 24;
      const top=Math.max(0,Math.floor(input.scrollTop/height)-1);
      const bottom=Math.min(gutter.length,Math.ceil((input.scrollTop+input.clientHeight)/height)+1);
      if(painted && painted===layer.lastChild && top>=first && bottom<=last) return;
      const margin=Math.max(12, bottom-top);
      first=Math.max(0,top-margin);
      last=Math.min(gutter.length,bottom+margin);
      const offset=(row:number,direction:number)=>{
        while(row>=0 && row<gutter.length){
          const line=Number(gutter[row].textContent);
          if(line>0) return starts[line-1] ?? text.length;
          row+=direction;
        }
        return row<0 ? 0 : text.length;
      };
      let start=offset(first,-1), end=offset(last,1);
      const from=firstRange(analysis.ranges,start), to=firstRange(analysis.ranges,end);
      if(to-from>4800){
        first=Math.max(0,top-6);
        last=Math.min(gutter.length,bottom+6);
        const bounds=input.getBoundingClientRect();
        // Range geometry requires the current text at the actual viewport.
        if(layer.childNodes.length!==1 || layer.firstChild?.nodeType!==Node.TEXT_NODE || layer.textContent!==text+'\n'){
          layer.textContent=text+'\n';
        }
        showOverlay();
        [start,end]=wrappedWindow(layer,analysis.ranges,from,to,bounds.top-8*height,bounds.bottom+8*height,text.length);
      }
      paintLayer(layer,text,analysis,start,end);
    }
    painted=layer.lastChild;
    showOverlay();
  }

  function schedulePaint() {
    if(!frame && analysis && visible) frame=requestAnimationFrame(paint);
  }

  async function analyze() {
    timer=0;
    if(!visible || composing || !input.isConnected || request || analysis) return;
    const captured=text, seq=generation;
    const active=new AbortController();
    request=active;
    const current=()=>!active.signal.aborted && seq===generation && input.isConnected && input.value===captured;
    try {
      const response=await fetch(endpoint,{
        method:'POST',credentials:'same-origin',signal:active.signal,
        headers:{'Content-Type':'application/json','X-CSRF-Token':form.querySelector<HTMLInputElement>('input[name=csrf_token]')?.value || ''},
        body:JSON.stringify({content:captured}),
      });
      if(!response.ok) throw new Error('Score analysis unavailable');
      const result:ScoreRanges & {relative?:boolean}=await response.json();
      if(!current()) return;
      if(result.relative){
        const {ranges}=result;
        let end=0;
        for(let i=0;i<ranges.length;i+=3){
          ranges[i]+=end;
          ranges[i+1]+=ranges[i];
          end=ranges[i+1];
        }
      }
      analysis=result;
      starts=result.ranges.length>=2400 ? lineStarts(captured) : [];
      painted=null;
      form.dataset.codeIntelligenceLane='server';
      form.dataset.highlightSpanCount=String(result.ranges.length/3);
      const status=colorStatus();
      if(status) status.hidden=true;
      schedulePaint();
    } catch {
      const status=colorStatus();
      if(current() && status) status.hidden=false;
    } finally {
      if(request===active) request=undefined;
    }
  }

  function change(){
    if(text===input.value) return;
    text=input.value;
    generation++;
    request?.abort();
    request=undefined;
    analysis=undefined;
    painted=null;
    // Leave typing and IME composition to the textarea. Reflowing the
    // entire syntax layer as plain text per key dominates large edits.
    if(overlay && !overlay.hidden && text.length>8192) overlay.hidden=true;
    clearTimeout(timer);
    timer=0;
    if(visible && !composing) timer=window.setTimeout(analyze,text.length>8192 ? 145 : 45);
  }

  colorStatus()?.addEventListener('click',event=>{
    if(!(event.target instanceof HTMLButtonElement)) return;
    input.focus({preventScroll:true});
    clearTimeout(timer);
    void analyze();
  },options);
  input.addEventListener('input',change,options);
  input.addEventListener('gosx:remote-input',change,options);
  input.addEventListener('compositionstart',()=>{composing=true},options);
  input.addEventListener('compositionend',()=>{
    composing=false;
    change();
    if(!timer) void analyze();
  },options);
  input.addEventListener('scroll',schedulePaint,{...options,passive:true});
  const size=new ResizeObserver(entries=>{
    const rect=entries[0].contentRect;
    const wasVisible=visible;
    visible=rect.width>0 && rect.height>0;
    if(!visible) return;
    painted=null;
    change();
    if(analysis) schedulePaint();
    // Showing a failure message changes the available height. Retrying
    // on that resize would immediately dismiss it or repeat the failure.
    else if(!wasVisible && !timer) void analyze();
  });
  size.observe(input);
  return {
    input, layer,
    refresh(){
      change();
      if(analysis && (layer.lastChild!==painted || !form.dataset.codeIntelligenceLane)){
        form.dataset.codeIntelligenceLane='server';
        painted=null;
        schedulePaint();
      }
    },
    dispose(){
      lifetime.abort();
      request?.abort();
      size.disconnect();
      cancelAnimationFrame(frame);
      clearTimeout(timer);
    },
  };
}

// Studio can replace a form, change the file in place, or leave Code alone
// during an edit in Arrange. Resolve its three unique IDs without walking the
// rest of the document, and disconnect an old provider before opening another.
const key=Symbol.for('cicada.score.highlights');
function install(){
  let active:ReturnType<typeof mountScore> | undefined;
  const refresh=()=>{
    const input=document.getElementById('editor-content') as HTMLTextAreaElement | null;
    const layer=document.getElementById('editor-highlight-content');
    if(active && active.input===input && active.layer===layer){
      active.refresh();
      return;
    }
    active?.dispose();
    active=undefined;
    if(input?.form?.dataset.codeIntelligenceServer && layer) active=mountScore(input.form,input,layer);
  };
  new MutationObserver(refresh).observe(document.documentElement,{childList:true,subtree:true});
  refresh();
  return refresh;
}
if(window[key]) window[key]();
else window[key]=install();
