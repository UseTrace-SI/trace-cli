'use strict';

// Repository text, notes and model replies are always plain text nodes.
const $ = id => document.getElementById(id);
const paths = {
  sidebar:'M3 4h18v16H3zM9 4v16',
  wrap:'M3 5h18M3 11h14a4 4 0 0 1 0 8h-4m3-3-3 3 3 3M3 18h5',
  folder:'M3 6a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2zM3 10h18',
  chevron:'M7 10l5 5 5-5', down:'M6 9l6 6 6-6',up:'M6 15l6-6 6 6',right:'M9 6l6 6-6 6',left:'M15 6l-6 6 6 6',
  local:'M5 4h14a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2zM12 17v3M8 20h8',
  branch:'M6 3v12m0 0a3 3 0 1 0 .01 0M18 3a3 3 0 1 0 .01 0M18 9c0 4-4 6-9 7',
  lock:'M6 10h12a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2zM8 10V7a4 4 0 0 1 8 0v3m-4 4v3',
  reload:'M20 10a8.2 8.2 0 1 0-.9 6M20 4v6h-6',
  command:'M9 9H6a3 3 0 1 1 3-3v12a3 3 0 1 1-3-3h12a3 3 0 1 1-3 3V6a3 3 0 1 1 3 3z',
  moon:'M20.7 14A9 9 0 0 1 10 3.3 9 9 0 1 0 20.7 14z',
  sun:'M12 7a5 5 0 1 0 .01 0M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1 1m12 12 1 1M5 19l1-1M18 6l1-1',
  eye:'M2 12s3-7 10-7 10 7 10 7-3 7-10 7-10-7-10-7zM12 9a3 3 0 1 0 .01 0',
  search:'M10 3a7 7 0 1 0 .01 0M15 15l6 6',
  jump:'M4 8h16M4 16h16M10 3L7 21m10-18-3 18',
  close:'M6 6l12 12M6 18 18 6',check:'M5 12l4 4 10-10',arrow:'M4 12h16m-6-6 6 6-6 6',
  history:'M3 4v6h6M3 10a9 9 0 1 1 1 7M12 7v5l3 2',
  person:'M12 3a4 4 0 1 0 .01 0M4 21v-2a5 5 0 0 1 5-5h6a5 5 0 0 1 5 5v2',
  turn:'M12 2v20M2 12h20M5 5l14 14M5 19 19 5M3 8l18 8M16 3 8 21M8 3l8 18M3 16l18-8',
  revert:'M4 5v6h6M4 11a8 8 0 1 1 3 8',
  note:'M5 3h11l4 4v14H5zM15 3v5h5M9 12h7M9 16h5',
  graph:'M5 3h5v5H5zM14 16h5v5h-5zM5 16h5v5H5zM7.5 8v8m0-4h9v4',
  brain:'M12 3 2 8l10 5 10-5-10-5zM2 12l10 5 10-5M2 16l10 5 10-5',
  empty:'M12 3a9 9 0 1 0 .01 0M9.5 9a2.6 2.6 0 1 1 4.1 2c-1.1.7-1.6 1.1-1.6 2.5M12 17h.01',
  copy:'M8 8h12v13H8zM15 8V3H3v13h5',
};
function el(tag,cls,text){
  const n=document.createElement(tag);
  if(cls)n.className=cls;
  if(text!=null)n.textContent=String(text);
  return n;
}
function icon(name){
  const i=el('i'),space='http://www.w3.org/2000/svg';
  const svg=document.createElementNS(space,'svg'),p=document.createElementNS(space,'path');
  for(const [k,v] of Object.entries({viewBox:'0 0 24 24',fill:'none',stroke:'currentColor','stroke-width':'1.7','stroke-linecap':'round','stroke-linejoin':'round','aria-hidden':'true'}))svg.setAttribute(k,v);
  p.setAttribute('d',paths[name]||paths.empty);
  svg.append(p);i.append(svg);
  return i;
}
function button(title,action,style='plain',glyph=''){
  const n=el('button',style);
  n.type='button';
  if(glyph)n.append(icon(glyph));
  if(title)n.append(el('span','',title));
  n.onclick=action;
  return n;
}
function blank(title,message,glyph='history'){
  const n=el('div','blank');
  n.append(icon(glyph),el('h3','',title),el('p','',message));
  return n;
}
const mac=/Mac/.test(navigator.platform);
const shortcut=key=>mac?'⌘ '+key:'Ctrl '+key;
const state={
  workspace:null,page:null,number:0,tab:'line',session:0,request:0,details:0,patch:0,
  memory:'',matches:[],search:0,searching:false,closed:new Set(),loading:false,back:[],forward:[]
};
const project=()=>state.workspace?.project;
const source=()=>state.page?.source;
const rows=()=>source()?.lines||[];
const current=()=>rows().find(r=>r.number===state.number);
const backend=()=>window.go.main.App;
const agentNames=new Map(Object.entries({'claude-code':'Claude Code','codex':'Codex','cursor':'Cursor','gemini-cli':'Gemini CLI','factory':'Factory','antigravity':'Antigravity'}));
const agent=s=>agentNames.get(s)||s||'Agent';
const short=s=>String(s||'').slice(0,9);
const kind=r=>['turn','note','human','baseline'].includes(r.kind)?r.kind:'unknown';
const filename=path=>path.split('/').pop();
function errorText(e){
  const text=String(e?.message||e||'Unable to read history.').slice(0,300);
  return text.charAt(0).toUpperCase()+text.slice(1)+(/[.?!]$/.test(text)?'':'.');
}

let timer;
function notify(message){
  clearTimeout(timer);
  $('notice').textContent=message;
  $('notice').hidden=false;
  timer=setTimeout(()=>$('notice').hidden=true,5500);
}
function busy(value){
  state.loading=value;
  $('busy').hidden=!value;
  for(const name of ['local','shared','folder','open','openReview','reload'])$(name).disabled=value;
}
function closeDrawer(){
  state.patch++;
  $('drawer').hidden=true;
  $('drawer').replaceChildren();
}
function resetSelection(keepFind=false){
  state.request++;state.details++;
  state.page=null;state.number=0;state.tab='line';
  clearSearch();
  $('code').replaceChildren();
  $('details').replaceChildren();
  $('path').replaceChildren();
  if(!keepFind){
    $('needle').value='';
    $('findBar').hidden=true;
    $('matchCase').setAttribute('aria-pressed','false');
  }
  closeDrawer();
  renderFooter();
}
function clearDialog(){
  if($('dialog').open)return;
  $('dialog').classList.remove('memoryReview');
  $('dialogTitle').textContent='';
  $('dialogBody').replaceChildren();
}
function resetProject(workspace){
  if($('dialog').open)$('dialog').close();
  clearDialog();
  state.workspace=workspace;
  state.closed.clear();state.memory='';
  state.back=[];state.forward=[];historyButtons();
  $('filter').value='';
  $('tree').replaceChildren();
  $('projectInfo').replaceChildren();
  for(const id of ['notice','startError']){
    $(id).hidden=true;$(id).textContent='';
  }
  $('modes').hidden=$('reload').hidden=$('workspace').hidden=!workspace;
  $('welcome').hidden=!!workspace;
  $('name').textContent=project()?.name||'Open repository';
  $('name').title=$('name').textContent;
  resetSelection();
}
async function workspace(action,review=false){
  if(state.loading)return;
  const id=++state.session;
  const old=action==='reload'?source()?.path:null,oldLine=state.number;
  const api=backend();
  busy(true);
  try{
    let result;
    if(action==='start')result=await api.Start();
    if(action==='reload'&&state.workspace)result=await api.Reload(state.workspace.id,review);
    if(action==='choose')result=await api.Choose(state.reviewOnly||review);
    if(!result||id!==state.session)return;
    resetProject(result);
    const p=project();
    $('local').setAttribute('aria-pressed',!p.review);
    $('shared').setAttribute('aria-pressed',p.review);
    $('fileLabel').textContent=p.review?'Files with notes':'Recent files';
    $('graph').hidden=$('brain').hidden=p.review;
    $('line').textContent=p.review?'Shared origin':'Origin';
    renderFiles();renderProjectInfo();
    if(result.focus){
      const {path,line}=result.focus;
      if(p.files.includes(path))await read(path,line);
      else{
        $('code').append(blank('File unavailable','The requested file is outside the current Trace file list. Choose a listed file or refresh after a new recording.'));
        details();
      }
    }else if(p.files.length){
      const keep=old&&p.files.includes(old);
      await read(keep?old:p.files[0],keep?oldLine:0);
    }else{
      $('code').append(blank('No recorded files',p.review?'This revision has no readable files with shared notes.':'Record a file edit with Trace, then refresh this view.'));
      details();
    }
  }catch(e){
    if(id!==state.session)return;
    if(project())notify(errorText(e));
    else{$('startError').textContent=errorText(e);$('startError').hidden=false}
  }finally{if(id===state.session)busy(false)}
}
async function closeProject(){
  state.session++;
  resetProject(null);busy(false);
  await backend().Close();
}
function renderProjectInfo(){
  const p=project();
  const head=el('div'),msg=el('p');
  head.append(icon(p.review?'branch':'local'),p.review?'Commit '+short(p.commit):'Local history');
  msg.textContent=p.review?'Showing claims on committed lines. Private turns stay hidden.':'Up to 100 recently edited files. Refresh to see new turns.';
  $('projectInfo').replaceChildren(head,msg);
  if(p.review&&(p.skipped||p.trust_problems)){
    $('projectInfo').append(el('p','warning',String(p.skipped||0)+' skipped notes · '+(p.trust_problems||0)+' trust issues'));
  }
}
function fileIcon(file){
  const ext=file.includes('.')?file.split('.').pop().toLowerCase():'';
  return /^[a-z0-9]{1,3}$/.test(ext)?el('span','fileType '+ext,ext.toUpperCase()):icon('note');
}
function renderFiles(){
  const tree=$('tree'),p=project();
  if(!p)return;
  const input=$('filter').value.trim().toLowerCase();
  const jump=/^(.+):([0-9]+)$/.exec(input);
  const search=jump?jump[1]:input;
  const line=jump?Number(jump[2]):0;
  const invalid=jump&&(!line||line>1048576);
  const files=invalid?[]:p.files.filter(f=>f.toLowerCase().includes(search));
  if(jump)files.sort((a,b)=>Number(b.toLowerCase()===search)-Number(a.toLowerCase()===search));
  $('fileCount').textContent=files.length;
  const groups=new Map();
  for(const f of files){
    const dir=f.split('/').slice(0,-1).join('/');
    if(!groups.has(dir))groups.set(dir,[]);
    groups.get(dir).push(f);
  }
  const content=document.createDocumentFragment();
  for(const [folder,list] of groups){
    if(folder){
      const expanded=search||!state.closed.has(folder);
      const b=button('',()=>{
        if(search)return;
        if(expanded)state.closed.add(folder);else state.closed.delete(folder);
        renderFiles();
      },'group');
      b.append(icon(expanded?'down':'right'),icon('folder'),el('span','ellipsis',folder));
      b.setAttribute('aria-expanded',String(!!expanded));b.title=folder;
      b.disabled=!!search;content.append(b);
      if(!expanded)continue;
    }
    for(const f of list){
      const b=button('',()=>{navigate(f,line);$('code').focus()},folder?'indent':'plain');
      b.title=line?f+':'+line:f;b.dataset.path=f;
      b.append(fileIcon(f),el('span','ellipsis',filename(f)));
      b.setAttribute('aria-current',String(source()?.path===f));
      content.append(b);
    }
  }
  if(!files.length)content.append(blank(search?'No matching files':'No files yet',search?'Try a shorter file name.':'Refresh after a recorded edit.','search'));
  if(invalid)tree.replaceChildren(blank('Invalid line','Enter a number between 1 and 1,048,576.'));
  else tree.replaceChildren(content);
}

function position(){
  return {path:source().path,line:state.number,tab:state.tab};
}
function historyButtons(){
  $('back').disabled=!state.back.length;
  $('forward').disabled=!state.forward.length;
}
function navigate(path,line=0){
  if(source()&&(source().path!==path||line!==state.number)){
    state.back.push(position());
    if(state.back.length>100)state.back.shift();
    state.forward=[];
  }
  historyButtons();
  return read(path,line,'line');
}
function travel(direction){
  const other=direction==='back'?'forward':'back';
  const dest=state[direction].pop();
  if(!dest)return;
  if(source())state[other].push(position());
  historyButtons();
  return read(dest.path,dest.line,dest.tab);
}
async function read(path,line=0,tab='',fromMatch=false){
  if(!project()?.files.includes(path))return;
  const keep=source()?.path===path;
  const previousTab=state.tab;
  const previous=state.page,keepFind=keep&&!$('findBar').hidden;
  const query=$('needle').value,exact=caseSensitive(),matches=state.matches;
  resetSelection(keepFind);
  if(keep)state.tab=previousTab;
  if(tab)state.tab=tab;
  if($('filter').value&&!path.toLowerCase().includes($('filter').value.trim().toLowerCase()))$('filter').value='';
  state.closed.delete(path.split('/').slice(0,-1).join('/'));
  renderFiles();
  const req=state.request;
  const dir=path.slice(0,path.length-filename(path).length);
  $('path').append(fileIcon(path));
  if(dir)$('path').append(el('span','ellipsis dir',dir));
  $('path').append(el('span','ellipsis',filename(path)));
  $('path').title=path;
  $('code').append(blank('Reading history…',path));
  $('tree').querySelectorAll('[data-path]').forEach(b=>b.setAttribute('aria-current',String(b.dataset.path===path)));
  try{
    let page;
    try{
      page=fromMatch?await backend().ReadMatch(state.workspace.id,previous.id,line):
        await backend().Read(state.workspace.id,path,Math.max(line,1));
    }
    catch(e){
      if(req!==state.request)return;
      if(fromMatch||line<=1||!errorText(e).includes('outside'))throw e;
      page=await backend().Read(state.workspace.id,path,1);
      notify('This line is outside the file. Showing the first page.');
    }
    if(req!==state.request)return;
    state.page=page;
    // On initial open, focus the latest visible turn or shared note.
    const start=rows().find(r=>r.number===line)||
      rows().find(r=>r.step&&r.step===source().edits?.[0]?.step)||
      rows().find(r=>r.kind==='turn'||r.kind==='note')||rows()[0];
    state.number=start?.number||0;
    renderCode();renderFooter();details();
    if(keepFind&&!$('findBar').hidden){
      // ReadMatch checks the version again before we reuse the result list.
      if(fromMatch&&query===$('needle').value&&exact===caseSensitive()){
        state.matches=matches;
        markMatches();searchCount();
      }else findMatches(query!==$('needle').value||exact!==caseSensitive());
    }
  }catch(e){
    if(req!==state.request)return;
    const msg=blank('File unavailable',errorText(e),'empty');
    if(keepFind)closeFind();
    msg.append(button('Try again',()=>read(path,line),'outline','reload'));
    $('code').replaceChildren(msg);details();
  }
}

// A small lexical highlighter keeps the original text and spaces verbatim.
// Attribution always comes from Trace, independently of these colors.
const tokenPattern=/(\/\/.*|#.*$|\/\*.*?\*\/)|("(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`(?:\\.|[^`\\])*`)|\b(import|export|default|function|from|return|const|var|let|if|else|true|false|async|await|assert|def|class|as|in|for|of|type|interface|new|throw|try|catch|null|break|package|func|go|defer|range|struct|switch|case|fn|pub|use|mut|impl|match|yield|while|continue|void|self|this|None|True|False)\b|\b(\d[\d_.]*)\b|([a-zA-Z_$][\w$]*)(?=\s*\()/g;
function highlight(node,text,path){
  if(text.length>3000||!/\.(?:[cm]?[tj]sx?|go|py|rs|rb|c|cc|h|java|kt|swift|json|sh|css)$/.test(path)){
    node.textContent=text;return;
  }
  let cursor=0;
  for(const m of text.matchAll(tokenPattern)){
    const type=m[1]?'comment':m[2]?'string':m[3]?'keyword':m[4]?'number':'function';
    node.append(text.slice(cursor,m.index),el('span','token-'+type,m[0]));
    cursor=m.index+m[0].length;
  }
  node.append(text.slice(cursor));
}
function renderCode(){
  if(!rows().length){$('code').replaceChildren(blank('Empty file','There are no lines at this revision.'));return}
  const list=el('div','sourceList');
  let last='';
  for(const row of rows()){
    const origin=kind(row),line=el('div','row '+origin);
    line.id='l'+row.number;line.dataset.line=row.number;
    line.setAttribute('role','option');
    line.setAttribute('aria-selected',String(row.number===state.number));
    const gutter=el('span','gutter',row.number),text=el('span','codeText');
    highlight(text,row.text,source().path);
    line.append(gutter,text);
    const key=origin+'/'+(row.step||row.note?.turn||row.agent||'');
    if(last!==key&&['turn','human','note'].includes(origin)){
      const label=origin==='turn'?agent(row.agent)+' · '+row.step:
        origin==='human'?'Human':row.note?.contributor==='human'?'Human claim':agent(row.agent)+' claim';
      line.append(el('span','tag',label));
    }
    last=key;
    line.onclick=()=>{
      if(!window.getSelection().isCollapsed)return;
      select(row.number);
      $('code').focus({preventScroll:true});
    };
    list.append(line);
  }
  $('code').replaceChildren(list);
  $('code').scrollTop=0;$('code').scrollLeft=0;
  $('code').setAttribute('aria-activedescendant','l'+state.number);
  requestAnimationFrame(()=>scrollToLine(state.number));
}
function scrollToLine(n){
  const item=$('l'+n);
  if(!item)return;
  const box=$('code'),highlight=item.querySelector('mark');
  const rect=box.getBoundingClientRect(),hit=highlight?.getClientRects()[0];
  const y=hit?hit.top-rect.top+box.scrollTop:item.offsetTop;
  const height=hit?hit.height:item.offsetHeight;
  if(y<box.scrollTop||y+height>box.scrollTop+box.clientHeight){
    box.scrollTop=Math.max(0,y-box.clientHeight*.35);
  }
  if(hit&&!box.classList.contains('wrapped')){
    const left=item.querySelector('.gutter').getBoundingClientRect().right+12;
    if(hit.left<left||hit.right>rect.left+box.clientWidth-12){
      box.scrollLeft+=hit.left-left-24;
    }
  }
}
function select(n){
  if(!source()||n<1||n>source().total||!Number.isSafeInteger(n))return;
  if(!$('l'+n)){read(source().path,n);return}
  if(state.number!==n){
    $('l'+state.number)?.setAttribute('aria-selected','false');
    state.number=n;
    $('l'+n).setAttribute('aria-selected','true');
    $('code').setAttribute('aria-activedescendant','l'+n);
    if(!$('findBar').hidden&&!state.searching)searchCount();
    closeDrawer();
    if(state.tab!=='brain')details();
  }
  scrollToLine(n);
}
function renderFooter(){
  const start=rows()[0]?.number||0,end=rows().at(-1)?.number||0,total=source()?.total||0;
  $('legend').replaceChildren();
  for(const [k,t] of [['turn','Agent'],['human','Human'],['note','Shared']]){
    if(rows().some(r=>kind(r)===k))$('legend').append(el('span',k,t));
  }
  $('prevPage').disabled=start<=1;$('nextPage').disabled=end>=total;
  $('range').textContent=total?start+'–'+end+' of '+total:'0 lines';
  $('range').disabled=$('jump').disabled=$('search').disabled=!total;
  $('prevPage').onclick=()=>select(start-1);
  $('nextPage').onclick=()=>select(end+1);
}
const caseSensitive=()=>$('matchCase').getAttribute('aria-pressed')==='true';
let searchTimer;
function clearSearch(){
  clearTimeout(searchTimer);
  state.search++;state.searching=false;state.matches=[];
  $('found').textContent='';
  $('next').disabled=$('previous').disabled=true;
}
// Line numbers are sorted. A file made of short lines can have hundreds
// of thousands of hits, so avoid scanning the full list for each row.
function matchIndex(line){
  let lo=0,hi=state.matches.length;
  while(lo<hi){
    const mid=(lo+hi)>>>1;
    if(state.matches[mid]<line)lo=mid+1;else hi=mid;
  }
  return lo;
}
function markMatches(){
  const query=$('needle').value;
  const literal=query&&new RegExp(query.replace(/[.*+?^${()|[\]\\]/g,'\\$&'),caseSensitive()?'gu':'giu');
  let next=matchIndex(rows()[0]?.number||1);
  for(const row of rows()){
    const item=$('l'+row.number);
    if(!item)continue;
    const hit=state.matches[next]===row.number;
    if(hit)next++;
    if(!hit&&!item.hasAttribute('data-match'))continue;
    item.toggleAttribute('data-match',hit);
    const code=item.querySelector('.codeText');
    code.replaceChildren();
    if(!hit||!literal){highlight(code,row.text,source().path);continue}
    // Never render repository text as markup. Bound the number of nodes
    // produced by very long lines with a frequently repeated literal.
    let end=0,count=0;
    for(const match of row.text.matchAll(literal)){
      code.append(row.text.slice(end,match.index),el('mark','',match[0]));
      end=match.index+match[0].length;
      if(++count===64)break;
    }
    code.append(row.text.slice(end));
  }
  requestAnimationFrame(()=>scrollToLine(state.number));
}
function findMatches(move=true){
  clearSearch();
  markMatches();
  const text=$('needle').value,order=state.search,page=state.page;
  if(!text||!page)return;
  state.searching=true;
  $('found').textContent='Finding…';
  searchTimer=setTimeout(async()=>{
    try{
      const lines=await backend().Find(state.workspace.id,page.id,text,caseSensitive());
      if(order!==state.search)return;
      state.matches=lines;state.searching=false;
      markMatches();searchCount();
      if(move&&lines.length){
        const idx=matchIndex(state.number);
        revealMatch(lines[idx]??lines[0]);
      }
    }catch(e){
      if(order!==state.search)return;
      state.searching=false;
      $('found').textContent='Unavailable';
      notify(errorText(e));
    }
  },120);
}
function searchCount(){
  const index=matchIndex(state.number),n=state.matches.length;
  $('found').textContent=!$('needle').value?'':state.matches[index]===state.number?
    (index+1)+' / '+n:n+' '+(n===1?'line':'lines');
  $('next').disabled=$('previous').disabled=!n;
}
function revealMatch(line){
  if(!source())return;
  if($('l'+line))select(line);
  else read(source().path,line,'',true);
}
function findNext(offset){
  const n=state.matches.length;
  if(!n)return;
  const index=matchIndex(state.number);
  const skip=state.matches[index]===state.number||offset<0?offset:0;
  revealMatch(state.matches[(index+n+skip)%n]);
}
function closeFind(){
  $('findBar').hidden=true;
  $('needle').value='';
  clearSearch();markMatches();
  $('code').focus();
}
function section(title=''){
  const node=el('section','section');
  if(title)node.append(el('h3','sectionTitle',title));
  return node;
}
function status(text,tone=''){
  const n=el('span','status '+tone);
  if(tone==='good')n.append(icon('check'));
  n.append(text);
  return n;
}
function facts(entries){
  const list=el('dl','info');
  for(const [key,value,mono] of entries){
    if(!value)continue;
    const data=el('dd');
    if(mono)data.append(el('code','',value));else data.textContent=value;
    list.append(el('dt','',key),data);
  }
  return list;
}
function details(){
  const id=++state.details;
  const target=$('details'),r=current();
  target.replaceChildren();target.scrollTop=0;
  for(const name of ['line','graph','brain'])$(name).setAttribute('aria-pressed',String(name===state.tab));
  if(!project())return;
  if(state.tab==='brain'&&!project().review){showMemory(target,id);return}
  if(!r){target.append(blank('No line selected','Select a source line to inspect its history.','eye'));return}
  if(state.tab==='graph'&&!project().review){showGraph(target,id,r);return}
  const k=kind(r),note=r.note;
  const block=section(),location=el('div','location');
  const quality=note?.inferred||note?.carried_from?'inferred':note?'shared claim':r.confidence||'uncertain';
  location.append(el('span','', 'Line '+r.number),status(quality.charAt(0).toUpperCase()+quality.slice(1),
    quality==='exact'?'good':['uncertain','inferred'].includes(quality)?'warn':''));
  block.append(location);
  const headline=el('div','who '+k),avatar=el('span','avatar'),identity=el('div');
  const [title,subtitle,glyph]=({
    turn:[agent(r.agent),'Step '+r.step+(r.model?' · '+r.model:''),'turn'],
    human:['Human edit','Outside a recorded turn','person'],
    baseline:['Baseline','Present before recording','history'],
    note:[note?.contributor==='human'?'Human claim':(r.agent?agent(r.agent):'Contributor claim'),'Shared Git note','note'],
    unknown:['Unknown origin','No reliable line match','empty']
  })[k];
  avatar.append(icon(glyph));identity.append(el('strong','',title),el('small','',subtitle));
  headline.append(avatar,identity);block.append(headline);
  if(k==='turn'&&r.request)block.append(el('blockquote','request',r.request));
  if(k!=='turn'&&!note)block.append(el('p','supplement',r.message||'No recorded request is available for this line.'));
  if(note){
    block.append(facts([['Contributor',note.contributor],['Signature',note.signature],['Signer',note.signer,true],
      ['Turn ID',note.turn,true],['Carried from',short(note.carried_from),true]]));
    const evidence=[];
    if(note.carried_from)evidence.push('Trace matched this line to an earlier commit after a merge.');
    if(note.inferred)evidence.push('The link to the original turn is based on timing.');
    evidence.push('A signature identifies a signing key. Authorship remains a claim.');
    block.append(el('p','supplement',evidence.join(' ')));
  }
  if(k==='turn'&&!project().review&&r.step){
    const actions=el('div','controls');
    actions.append(button('Preview revert',()=>preview(r.step),'primary','revert'),
      button('Turn details',()=>handoff(r.step),'outline','history'));
    block.append(actions,el('div','readOnly','Preview only · No files will change'));
  }
  target.append(block);
  const evidence=section('Evidence');
  evidence.append(facts([['Source',note?'Git notes':k==='turn'?'Local recording':k==='human'?'Local edit':k==='baseline'?'First snapshot':'Unavailable'],
    ['Commit',short(r.commit),true],['Origin commit',r.origin_commit!==r.commit?short(r.origin_commit):'',true],
    ['Rewrites',r.rewrites?.join(' → ')],['Trust revision',short(project().trust_commit),true]]));
  if(r.confidence==='normalized')evidence.append(el('p','muted','The code matched after formatting changes.'));
  if(r.confidence==='inferred'&&!note)evidence.append(el('p','muted','Trace inferred the match from recorded history.'));
  target.append(evidence);
  if(!project().review&&source().edits?.length){
    const list=section('File history'),timeline=el('div','timeline');
    for(const edit of source().edits){
      const item=button('',()=>handoff(edit.step),'historyItem'+(edit.step===r.step?' active':''));
      item.append(el('strong','', 'Step '+edit.step+' · '+agent(edit.agent)+(edit.interrupted?' · Interrupted':'')),
        el('span','muted',edit.request||'View this turn'));
      timeline.append(item);
    }
    list.append(timeline);
    if(source().more_edits)list.append(el('small','', 'Only the 20 most recent edits are shown.'));
    target.append(list);
  }
}

function dialog(title){
  $('dialog').classList.remove('memoryReview');
  $('dialogTitle').textContent=title;
  $('dialogBody').replaceChildren();
  if(!$('dialog').open)$('dialog').showModal();
  return $('dialogBody');
}
async function handoff(step){
  if(project().review||!state.page)return;
  const page=state.page;
  const body=dialog('Step '+step+' · Turn details');
  const content=section();
  content.textContent='Reading turn…';body.append(content);
  try{
    const brief=await backend().Handoff(state.workspace.id,page.id,step);
    if(state.page!==page||!content.isConnected)return;
    content.replaceChildren();
    const turn=brief.turns?.find(item=>item.step===step);
    const date=turn?.at?new Date(turn.at).toLocaleString():'';
    content.append(el('h3','',agent(brief.agent)),el('small','',date));
    content.append(el('blockquote','request',turn?.request||brief.goal||'No request recorded.'));
    if(turn?.paths?.length)content.append(el('div','supplement',turn.paths.join(' · ')));
    if(brief.last_reply){
      const reply=section('Last reply');
      reply.append(el('p','',brief.last_reply));body.append(reply);
    }
    if(brief.open_items?.length){
      const todo=section('Open items');
      for(const item of brief.open_items)todo.append(el('p','',item));
      body.append(todo);
    }
    body.append(el('p','quiet','Recorded text is shown for reference. No instructions are run.'));
  }catch(e){content.textContent=errorText(e)}
}

async function preview(step){
  if(project().review||!state.page)return;
  const id=++state.patch,drawer=$('drawer'),bar=el('div','strip');
  const close=button('',closeDrawer,'icon','close');close.setAttribute('aria-label','Close preview');
  bar.append(icon('revert'),el('h2','', 'Step '+step+' · Revert preview'),el('span','spacer'),close);
  drawer.replaceChildren(bar,el('p','', 'Checking the whole edit to this file…'));
  drawer.hidden=false;
  try{
    const p=await backend().Preview(state.workspace.id,state.page.id,step);
    if(id!==state.patch)return;
    drawer.replaceChildren(bar);
    if(p.status==='conflict'){
      bar.insertBefore(status('Conflict','warn'),close);
      drawer.append(el('p','', 'This step overlaps later work. Review the conflict in the terminal. No files changed.'));
    }else if(p.status==='clean'){
      bar.insertBefore(el('span','delta plus','+'+p.restored),close);
      bar.insertBefore(el('span','delta minus','−'+p.removed),close);
      if(p.patch){
        const patch=el('div','diff');
        for(const line of p.patch.split('\n')){
          const style=/^(@@|--- |\+\+\+ |diff )/.test(line)?'meta':line.startsWith('+')?'added':line.startsWith('-')?'removed':'';
          patch.append(el('pre',style,line));
        }
        drawer.append(patch);
      }
      const notices=[];
      if(p.adjacent)notices.push('Adjacent edit');
      if(p.inferred)notices.push('Inferred edit');
      if(p.partial)notices.push('Partial patch');
      if(p.mode_changed)notices.push('Mode change');
      if(p.action&&p.action!=='edit')notices.push(p.action);
      notices.push('All changes from this step in the selected file · No files changed');
      drawer.append(el('p','',notices.join(' · ')));
    }else drawer.append(el('p','', 'There is no remaining change to revert in this file.'));
  }catch(e){
    if(id===state.patch)drawer.replaceChildren(bar,el('p','warning',errorText(e)));
  }
  scrollToLine(state.number);
}

function locationLink(item){
  const location=item.file+(item.line?':'+item.line:'');
  if(!item.line||!project().files.includes(item.file))return el('code','',location);
  const link=button(location,()=>navigate(item.file,item.line),'locationLink','arrow');
  link.title='Inspect '+location;
  return link;
}
async function showGraph(target,id,row){
  const top=section('Impact · Line '+row.number);
  top.append(el('p','muted','Reading the local Graph index…'));
  target.append(top);
  try{
    const report=await backend().Impact(state.workspace.id,state.page.id,row.number);
    if(id!==state.details)return;
    top.replaceChildren(el('h3','sectionTitle','Impact · Line '+row.number));
    const fresh=report.freshness?.state;
    if(fresh==='fresh')top.append(status('Index matches checkout','good'));
    else top.append(el('p','warning',fresh==='stale'?'The index is stale. Results may describe an earlier version.':'Index freshness is unknown.'));
    if(!report.changed?.length)top.append(el('p','supplement','No indexed declaration covers this line.'));
    const tests=new Map((report.tests||[]).map(t=>[t.id,t]));
    for(const c of report.changed||[]){
      const group=section(c.kind+' · Line '+c.line);
      group.append(el('h3','',c.name||'Module'));
      if(c.unknown_calls)group.append(el('small','',c.unknown_calls+' unresolved calls'));
      const callers=section('Callers · '+c.caller_count);
      for(const item of c.callers||[]){
        const entry=el('div','entry');
        entry.append(el('h3','',item.name),locationLink(item),el('small','',item.evidence));
        callers.append(entry);
      }
      if(!c.callers?.length)callers.append(el('p','muted','No linked callers in the index.'));
      const related=section('Related tests · '+(c.tests||[]).length);
      for(const link of c.tests||[]){
        const test=tests.get(link.test);
        if(!test)continue;
        const entry=el('div','entry');
        entry.append(el('h3','',test.name||test.file),locationLink(test),
          el('small','',[link.how,link.evidence].filter(Boolean).join(' · ')));
        related.append(entry);
      }
      if(!c.tests?.length)related.append(el('p','muted','No related tests found. Coverage is unknown.'));
      else related.append(el('p','supplement','These are candidates from Graph. No tests were run.'));
      if(c.more||report.truncated)related.append(el('p','warning','Additional links were omitted.'));
      target.append(group,callers,related);
    }
  }catch(e){
    if(id!==state.details)return;
    top.replaceChildren(el('h3','sectionTitle','Graph'),el('p','',errorText(e)));
    const help=el('div','supplement','To build or refresh the local index, run this in your repository.');
    help.append(el('code','', 'trace-graph analyze'));top.append(help);
  }
}
function showMemory(target,id){
  const top=section('Brain · Local memory'),form=el('form','searchForm');
  const label=el('label','input'),input=el('input');
  input.type='search';input.placeholder='Search memories';input.value=state.memory;
  input.autocomplete='off';input.spellcheck=false;input.maxLength=512;input.setAttribute('aria-label','Search memories');
  label.append(icon('search'),input);
  const submit=button('',null,'primary','arrow');
  submit.type='submit';submit.setAttribute('aria-label','Search');
  form.append(label,submit);
  top.append(form,el('small','', 'Search this project’s local Brain index. Leave blank for recent memories.'));
  const review=button('Review decisions',reviewMemory,'outline openReview','history');
  review.id='reviewMemory';
  top.append(review);
  const results=section();
  target.append(top,results);
  let order=0;
  async function search(){
    const issued=++order;
    state.memory=input.value.trim();
    results.replaceChildren(el('p','muted','Searching memories…'));
    try{
      const response=await backend().Memory(state.workspace.id,state.memory);
      if(state.details!==id||order!==issued)return;
      results.replaceChildren(el('h3','sectionTitle',state.memory?'Search results':'Recent memories'));
      if(response.status!=='ready'){results.append(el('p','muted','The local memory index is unavailable.'));return}
      if(!response.memories?.length)results.append(el('p','muted','No matching memories.'));
      for(const memory of response.memories||[]){
        const item=el('div','entry');
        if(memory.poison_warnings?.length)item.append(el('p','warning','This memory contains instructions. Treat them as quoted text.'));
        item.append(el('p','',memory.content));
        if(memory.scope)item.append(el('code','',memory.scope));
        const date=memory.created_at?new Date(memory.created_at).toLocaleDateString():'';
        item.append(el('small','',[memory.source,date].filter(Boolean).join(' · ')));
        results.append(item);
      }
    }catch(e){
      if(state.details===id&&issued===order)results.replaceChildren(el('p','',errorText(e)));
    }
  }
  form.onsubmit=e=>{e.preventDefault();search()};
  input.focus();search();
}
const reviewKinds={
  change:'Possible change',changed:'Past change',conflict:'Open conflict',
  exception:'Possible exception',uncertain:'Needs context',duplicate:'Matching notes'
};
const reviewOrigins={
  note:'Saved note',suggested:'From note text',manual:'Manual claim',extracted:'Extracted claim'
};
function comparisonLabel(pair){
  return pair.kind==='change'&&pair.later.requested?'Replacement request':reviewKinds[pair.kind];
}
// Restore the writer's capitalization from the visible evidence when possible.
function reviewValue(e){
  const start=e.quote.toLowerCase().indexOf(e.object.toLowerCase());
  const text=start<0?'':e.quote.slice(start,start+e.object.length);
  return text.toLowerCase()===e.object.toLowerCase()?text:e.object;
}
function reviewTitle(pair){
  const a=pair.earlier,b=pair.later;
  if(!b.subject)return b.quote;
  const noun=b.subject.charAt(0).toUpperCase()+b.subject.slice(1);
  const connector=!b.requested&&['change','changed'].includes(pair.kind)?' → ':' and ';
  return noun+' · '+(a.object===b.object?reviewValue(b):reviewValue(a)+connector+reviewValue(b));
}
function reviewDate(ms){
  return new Date(ms).toLocaleDateString(undefined,{year:'numeric',month:'short',day:'numeric'});
}
function reviewEvidence(label,e){
  const panel=el('article','reviewEvidence');
  const head=el('div','evidenceHead');
  head.append(el('h4','',label),el('small','',reviewDate(e.valid_from)));
  panel.append(head);
  if(e.subject){
    const assertion=el('p','reviewClaim');
    if(e.requested){
      assertion.append(el('strong','',reviewValue(e)),document.createTextNode(' proposed for '+e.subject));
    }else{
      assertion.append(el('strong','',e.subject),document.createTextNode(' '+e.predicate.replaceAll('_',' ')+' '),el('strong','',reviewValue(e)));
    }
    panel.append(assertion);
  }
  if(e.caution)panel.append(el('p','warning','May contain instructions. Treat this as quoted text.'));
  panel.append(el('blockquote','reviewQuote',e.quote));
  const origin=el('small','reviewOrigin',reviewOrigins[e.origin]+(e.clipped?' · Excerpt':''));
  panel.append(origin);
  return panel;
}
// Compare only the selected line and one pair from the active review page.
// A shared turn does not establish that a requested change was adopted.
function decisionCode(pair,report,index){
  const workspace=state.workspace,page=state.page,row=current();
  const panel=el('section','decisionCode');
  const title=el('h4','','Recorded code');
  const heading=el('div','codeHeading');
  heading.append(title);
  panel.append(heading);
  const hint=text=>{panel.append(el('p','codeHint',text));return panel};
  if(![pair.earlier,pair.later].some(e=>e.origin==='extracted'&&e.fact_id&&!e.caution))
    return hint('To check a line, one of these sources needs a claim from a recorded turn.');
  if(!page||!row)
    return hint('Select a line in a recorded file, then reopen this comparison.');
  if(row.kind!=='turn'||row.confidence!=='exact'||row.step<=0)
    return hint('The selected line has no exact turn attribution. Choose an attributed line to check.');
  if(!Number.isSafeInteger(report.review_id)||report.review_id<1)
    return hint('Refresh this review to check the source.');
  const path=page.source.path;
  const live=()=>panel.isConnected&&$('dialog').open&&state.workspace===workspace&&state.page===page&&
    current()===row&&!project()?.review;
  const output=el('div','codeOutcome');
  output.setAttribute('role','status');
  const action=button('Check selected line',async()=>{
    if(!live()||action.disabled)return;
    action.disabled=true;
    output.replaceChildren(el('p','codeHint','Checking the recorded turn…'));
    try{
      const link=await backend().CheckDecision(workspace.id,page.id,report.review_id,index,row.number);
      if(!live())return;
      const messages={
        'no-source':'Neither eligible source has a direct link to an imported turn.',
        'no-line':'No exact turn is recorded for this line.',
        'no-match':'No single source matches this line, step and session. The decision stays open for review.'
      };
      if(Object.hasOwn(messages,link.status)){
        output.replaceChildren(el('p','codeHint',messages[link.status]));
        return;
      }
      if(link.status!=='match'||!['earlier','later'].includes(link.side)||link.path!==path||
          link.number!==row.number||link.step!==row.step)throw new Error('The selection changed. Refresh the comparison.');
      const tied=pair.earlier.valid_from===pair.later.valid_from;
      const side=link.side==='earlier'?(tied?'First source':'Earlier source'):(tied?'Second source':'Later source');
      const stamp=el('strong','codeMatch',side+' and line '+row.number+' share step '+link.step);
      const commit=el('p','codeCommit',link.commit?'Line commit ':'No commit is recorded for this line.');
      if(link.commit)commit.append(el('code','',link.commit));
      const show=button('Open line origin',()=>{
        if(!live())return;
        $('dialog').close();
        state.tab='line';details();scrollToLine(row.number);
        $('line').focus();
      },'outline codeOrigin','history');
      const answer=el('div','codeAnswer'),source=el('div','codeSource');
      source.append(stamp,commit);
      answer.append(source,show);
      output.replaceChildren(answer,
        el('p','codeHint','A shared turn links the records. Check the code before treating a proposal as adopted or merged.'));
    }catch(e){
      if(live())output.replaceChildren(el('p','warning',errorText(e)));
    }finally{
      action.disabled=false;
      if(live())output.scrollIntoView({block:'nearest',inline:'nearest'});
    }
  },'outline checkDecision','history');
  heading.append(action);
  panel.append(el('code','decisionLocation',path+':'+row.number),output);
  return panel;
}
function reviewDetail(pair,report,index){
  const detail=el('section','reviewDetail');
  detail.setAttribute('aria-live','polite');
  const heading=el('div','reviewHeading');
  heading.append(el('span','reviewTag '+pair.kind,comparisonLabel(pair)),el('small','',report.scope));
  const title=pair.later.subject?reviewTitle(pair):'Matching notes';
  detail.append(heading,el('h3','reviewTitle',title),el('p','reviewReason',pair.reason));
  const pairBody=el('div','reviewPair');
  const tied=pair.earlier.valid_from===pair.later.valid_from;
  const laterLabel=pair.later.requested?'Requested':tied?'Second source':'Later';
  pairBody.append(reviewEvidence(tied?'First source':'Earlier',pair.earlier),reviewEvidence(laterLabel,pair.later));
  detail.append(pairBody);
  const provenance=el('details','reviewProvenance');
  provenance.append(el('summary','','Source IDs and timestamps'));
  for(const evidence of [pair.earlier,pair.later]){
    const group=el('div','evidenceIDs');
    group.append(el('code','',evidence.memory_id));
    if(evidence.fact_id)group.append(el('code','',evidence.fact_id));
    const dates=evidence.requested?'Requested '+new Date(evidence.recorded_at).toISOString():
      'Effective '+new Date(evidence.valid_from).toISOString()+' · Recorded '+new Date(evidence.recorded_at).toISOString();
    group.append(el('small','',dates));
    provenance.append(group);
  }
  detail.append(decisionCode(pair,report,index),provenance);
  return detail;
}
function reviewMemory(){
  if(!project()||project().review)return;
  const workspace=state.workspace,page=state.page;
  const body=dialog('Memory review');
  $('dialog').classList.add('memoryReview');
  const toolbar=el('div','reviewToolbar'),summary=el('span','reviewSummary');
  summary.setAttribute('role','status');
  function filter(label,options){
    const wrapper=el('label','reviewFilter',label),select=el('select');
    select.setAttribute('aria-label',label);
    for(const [value,text] of options){
      const option=el('option','',text);
      option.value=value;select.append(option);
    }
    wrapper.append(select);toolbar.append(wrapper);
    return select;
  }
  const scopes=[['project','Project']];
  if(page?.source?.path)scopes.push(['file','This file']);
  const scope=filter('Scope',scopes);
  const period=filter('Recorded',[['0','All time'],['7','Last 7 days'],['30','Last 30 days']]);
  const reload=button('',()=>load(0),'icon','reload');
  reload.setAttribute('aria-label','Refresh comparisons');reload.title='Refresh comparisons';
  toolbar.append(reload,summary);
  const warnings=el('div','reviewWarnings'),columns=el('div','reviewColumns');
  const foot=el('div','reviewFoot');
  foot.append(icon('lock'),el('span','','Read-only · Local sources are unverified. Nothing is sent or changed.'));
  body.append(toolbar,warnings,columns,foot);
  let generation=0;
  async function load(offset){
    const issued=++generation;
    const active=()=>state.workspace===workspace&&state.page===page&&!project()?.review&&issued===generation&&
      $('dialog').open&&columns.isConnected;
    if(!active())return;
    const file=scope.value==='file';
    const days=Number(period.value);
    const scopeName=file?page.source.path:'project';
    columns.replaceChildren(blank('Checking local evidence','Comparing notes and claims…','brain'));
    summary.textContent='Reading…';warnings.replaceChildren();
    try{
      const r=await backend().ReviewMemory(workspace.id,file?page.id:0,days,offset);
      if(!active())return;
      if(!r.read_only||!r.local_only||r.source_verified!==false||r.scope!==scopeName)throw new Error('The local review could not be verified');
      if(!r.items.length&&offset>0){load(0);return}
      const count=n=>n.toLocaleString();
      summary.textContent=count(r.total)+(r.total===1?' comparison':' comparisons')+' · '+count(r.notes)+' notes · '+count(r.facts)+' claims';
      if(r.truncated)warnings.append(el('p','warning','Input limit reached. These comparisons cover part of this scope.'));
      if(r.stale_omitted)warnings.append(el('p','reviewStale',count(r.stale_omitted)+(r.stale_omitted===1?' claim':' claims')+' skipped because the evidence changed or was unavailable.'));
      columns.replaceChildren();
      if(!r.items.length){
        const hint=days?'Try All time to include earlier decisions.':
          file?'This file uses its own scope. Choose Project for repository-wide decisions.':
          'Review compares explicit decisions and matching local notes. Other memories stay available in search.';
        columns.append(blank('No comparisons in this scope',hint,'brain'));
        return;
      }
      const rail=el('div','reviewRail'),list=el('div','reviewList'),panel=el('div','reviewPanel');
      list.setAttribute('role','group');list.setAttribute('aria-label','Comparisons');
      function select(i){
        Array.from(list.children).forEach((node,index)=>node.setAttribute('aria-pressed',String(index===i)));
        panel.replaceChildren(reviewDetail(r.items[i],r,i));
        panel.scrollTop=0;
      }
      r.items.forEach((p,i)=>{
        const row=button('',()=>select(i),'reviewChoice');
        const title=reviewTitle(p);
        row.append(el('span','choiceKind '+p.kind,comparisonLabel(p)),el('span','choiceTitle',title));
        row.title=title;row.setAttribute('aria-controls','memoryComparison');
        row.onkeydown=e=>{
          if(!['ArrowDown','ArrowUp','Home','End'].includes(e.key))return;
          e.preventDefault();
          const to=e.key==='Home'?0:e.key==='End'?r.items.length-1:Math.max(0,Math.min(r.items.length-1,i+(e.key==='ArrowDown'?1:-1)));
          select(to);list.children[to].focus();
        };
        list.append(row);
      });
      panel.id='memoryComparison';
      rail.append(list);
      if(offset||r.more){
        const pager=el('div','reviewPager');
        const prev=button('',()=>load(Math.max(0,offset-12)),'icon','left');
        const next=button('',()=>load(offset+r.items.length),'icon','right');
        prev.setAttribute('aria-label','Previous comparisons');next.setAttribute('aria-label','Next comparisons');
        prev.disabled=!offset;next.disabled=!r.more;
        pager.append(prev,el('small','',count(offset+1)+'–'+count(offset+r.items.length)+' of '+count(r.total)),next);
        rail.append(pager);
      }
      columns.append(rail,panel);select(0);
    }catch(e){
      if(!active())return;
      summary.textContent='Unavailable';
      columns.replaceChildren(blank('Could not open the review',errorText(e),'history'));
    }
  }
  scope.onchange=period.onchange=()=>load(0);
  load(0);scope.focus();
}
function goToLine(){
  if(!source()?.total)return;
  const body=dialog('Go to line');
  const form=el('form','searchForm'),label=el('label','input'),field=el('input');
  field.setAttribute('aria-label','Line number');field.type='number';field.value=state.number;
  field.min=1;field.max=source().total;field.required=true;
  const go=button('Go',null,'primary','arrow');go.type='submit';
  label.append(icon('jump'),field);form.append(label,go);
  form.onsubmit=e=>{e.preventDefault();$('dialog').close();navigate(source().path,Number(field.value));$('code').focus()};
  body.append(form,el('p','muted', 'Choose a line from 1 to '+source().total+'.'));
  field.focus();field.select();
}
const commands=[
  ['choose','Open repository','folder','O'],['reload','Refresh history','reload','R'],
  ['find','Filter files','search','P'],['jump','Go to line','jump','G'],
  ['sidebar','Toggle file list','sidebar','B'],['wrap','Toggle line wrapping','wrap',''],
  ['search','Find in file','search','F'],['line','Line origin','history','1'],
  ['graph','Related code and tests','graph','2'],['brain','Search memory','brain','3'],
  ['decisions','Review memory decisions','history',''],
  ['preview','Preview revert','revert',''],['theme','Switch theme','moon',''],
  ['close','Close repository','close','W'],
];
function available(name){
  if(name==='choose'||name==='theme')return true;
  if(!project())return false;
  if(['close','reload','find','line','sidebar','wrap'].includes(name))return true;
  if(name==='brain'||name==='decisions')return !project().review;
  if(!current())return false;
  if(name==='preview')return !project().review&&current().kind==='turn';
  if(name==='graph')return !project().review;
  return true;
}
function palette(){
  const box=dialog('Commands');
  const label=el('label','input'),query=el('input'),list=el('div');
  query.placeholder='Find a command';query.setAttribute('aria-label','Find a command');
  label.append(icon('search'),query);box.append(label,list);
  function show(){
    list.replaceChildren();
    for(const [id,name,glyph,key] of commands){
      if(!available(id)||!name.toLowerCase().includes(query.value.toLowerCase()))continue;
      const item=button(name,()=>{$('dialog').close();command(id)},'command',glyph);
      if(key||id==='wrap')item.append(el('span','spacer'),el('kbd','',key?shortcut(key):'Alt Z'));
      list.append(item);
    }
    if(!list.childElementCount)list.append(el('p','muted','No matching commands.'));
  }
  query.oninput=show;
  query.onkeydown=e=>{
    if(e.key==='Enter'){e.preventDefault();list.querySelector('button')?.click()}
    if(e.key==='ArrowDown'){e.preventDefault();list.querySelector('button')?.focus()}
  };
  list.onkeydown=e=>{
    if(e.key==='ArrowDown'){e.preventDefault();e.target.nextElementSibling?.focus()}
    if(e.key==='ArrowUp'){e.preventDefault();(e.target.previousElementSibling||query).focus()}
  };
  show();query.focus();
}
function showFiles(show){
  if(!show&&$('files').contains(document.activeElement))$('code').focus({preventScroll:true});
  $('files').hidden=!show;
  $('workspace').classList.toggle('noFiles',!show);
  $('sidebar').setAttribute('aria-expanded',String(show));
  requestAnimationFrame(()=>scrollToLine(state.number));
}
function command(name){
  if(name==='theme'){
    const dark=document.documentElement.classList.toggle('dark');
    $('theme').replaceChildren(icon(dark?'sun':'moon'));return;
  }
  if(name==='palette'){palette();return}
  if(!available(name))return;
  if(name==='choose')return workspace('choose');
  if(name==='reload')return workspace('reload',project().review);
  if(name==='close')return closeProject();
  if(name==='sidebar'){showFiles($('files').hidden);return}
  if(name==='wrap'){
    const active=$('code').classList.toggle('wrapped');
    $('wrap').setAttribute('aria-pressed',String(active));
    $('code').scrollLeft=0;
    requestAnimationFrame(()=>scrollToLine(state.number));
    return;
  }
  if(name==='find'){showFiles(true);$('filter').focus();$('filter').select();return}
  if(name==='jump'){goToLine();return}
  if(name==='search'){
    $('findBar').hidden=false;$('needle').focus();$('needle').select();findMatches(false);return;
  }
  if(name==='preview'){preview(current().step);return}
  if(name==='decisions'){reviewMemory();return}
  if(['line','graph','brain'].includes(name)){state.tab=name;details()}
}
async function init(){
  // Resizing, the find bar and the preview drawer can all reduce the
  // viewport without changing the current page or selected line.
  new ResizeObserver(()=>scrollToLine(state.number)).observe($('code'));
  for(const node of document.querySelectorAll('i[data-icon]'))node.replaceWith(icon(node.dataset.icon));
  if(!mac)for(const key of document.querySelectorAll('kbd'))key.textContent=key.textContent.replace('⌘','Ctrl');
  if(matchMedia('(prefers-color-scheme: dark)').matches)command('theme');
  for(const name of ['palette','reload','search','theme','line','graph','brain','jump','sidebar','wrap'])$(name).onclick=()=>command(name);
  $('range').onclick=goToLine;
  $('back').onclick=()=>travel('back');
  $('forward').onclick=()=>travel('forward');
  $('open').onclick=$('folder').onclick=()=>workspace('choose');
  $('openReview').onclick=()=>workspace('choose',true);
  $('local').onclick=()=>{if(project()?.review)workspace('reload',false)};
  $('shared').onclick=()=>{if(!project()?.review)workspace('reload',true)};
  $('filter').oninput=renderFiles;
  $('filter').onkeydown=e=>{
    if(e.key==='Enter')$('tree').querySelector('button[data-path]')?.click();
    if(e.key==='Escape'){$('filter').value='';renderFiles();$('code').focus()}
  };
  $('needle').oninput=()=>findMatches();
  $('needle').onkeydown=e=>{
    if(e.key==='Enter'&&!e.isComposing){e.preventDefault();findNext(e.shiftKey?-1:1)}
  };
  $('matchCase').onclick=()=>{
    $('matchCase').setAttribute('aria-pressed',String(!caseSensitive()));
    $('needle').focus();findMatches();
  };
  $('previous').onclick=()=>findNext(-1);$('next').onclick=()=>findNext(1);
  $('dismissFind').onclick=closeFind;
  $('closeDialog').onclick=()=>$('dialog').close();
  $('dialog').onclose=clearDialog;
  $('dialog').onclick=e=>{if(e.target===$('dialog'))$('dialog').close()};
  $('code').onkeydown=e=>{
    const next={ArrowDown:state.number+1,ArrowUp:state.number-1,Home:1,End:source()?.total,PageDown:Math.min(state.number+100,source()?.total),PageUp:Math.max(1,state.number-100)}[e.key];
    if(typeof next==='number'){e.preventDefault();select(next)}
  };
  document.addEventListener('keydown',e=>{
    if($('dialog').open)return;
    if(e.key==='F3'&&!e.altKey&&!e.ctrlKey&&!e.metaKey){
      e.preventDefault();
      if($('findBar').hidden)command('search');
      else findNext(e.shiftKey?-1:1);
      return;
    }
    if(e.altKey&&!e.ctrlKey&&!e.metaKey&&!e.shiftKey&&e.code==='KeyZ'&&!e.target.closest?.('input,textarea')){
      e.preventDefault();if(!e.repeat)command('wrap');return;
    }
    if(e.altKey&&['ArrowLeft','ArrowRight'].includes(e.key)){
      e.preventDefault();travel(e.key==='ArrowLeft'?'back':'forward');return;
    }
    if(e.key==='Escape'){
      if(!$('findBar').hidden)closeFind();
      else if(!$('drawer').hidden)closeDrawer();
    }
    if(!(e.metaKey||e.ctrlKey)||e.altKey||e.shiftKey)return;
    const key=e.key.toUpperCase();
    const name=key==='K'?'palette':commands.find(x=>x[3]===key)?.[0];
    if(name){e.preventDefault();if(!e.repeat)command(name)}
  });
  window.runtime?.EventsOn('command',name=>{if(!$('dialog').open)command(name)});
  if(!window.go?.main?.App){
    $('startError').hidden=false;$('startError').textContent='Open the Trace Desktop application to connect to local history.';
    $('open').disabled=$('folder').disabled=$('openReview').disabled=true;return;
  }
  busy(true);
  try{
    state.reviewOnly=await backend().ReviewOnly();
    if(state.reviewOnly){
      $('local').hidden=$('openReview').hidden=true;
      $('introText').textContent='Open a Git repository to review committed lines and shared notes. This window cannot open private history.';
      $('private').lastChild.textContent='Shared notes only';
    }
  }catch(e){
    $('startError').textContent=errorText(e);$('startError').hidden=false;return;
  }
  busy(false);
  await workspace('start');
}
document.addEventListener('DOMContentLoaded',init);
