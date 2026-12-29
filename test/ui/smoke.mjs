// Isolated UI tests for interaction and large pages. Go integration tests
// exercise the actual CLI bridge and its private loopback connection.
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import { chromium } from 'playwright-core';

const chrome = process.env.CHROME_BIN || '/usr/bin/google-chrome';
const browser = await chromium.launch({executablePath:chrome, headless:true, chromiumSandbox:true});
const desktop = await browser.newPage({viewport:{width:1400,height:870}});
const errors=[],requests=[];
desktop.on('pageerror', e=>errors.push(e.message));
desktop.setDefaultTimeout(6500);
try {
  const origin='https://desktop.invalid';
  await desktop.route('**/*',async route=>{
    const url=new URL(route.request().url());
    if(url.origin!==origin||!/^\/(?:index\.html|app\.css|app\.js|trace\.svg|fonts\/[\w-]+\.ttf)$/.test(url.pathname)){
      requests.push(url.origin+url.pathname);
      return route.abort();
    }
    const body=await readFile(new URL('../../frontend'+url.pathname,import.meta.url));
    const contentType={js:'application/javascript',html:'text/html',svg:'image/svg+xml',ttf:'font/ttf',css:'text/css'}[url.pathname.split('.').pop()];
    return route.fulfill({contentType,body});
  });
  await desktop.addInitScript(()=>{
    window.calls=[];
    let id=0,selection=0,shared=false;
    const delay=ms=>new Promise(r=>setTimeout(r,ms));
    const textAt=number=>{
      if(number===8)return '<img src="https://sentinel.invalid/" alt="quoted">';
      if(number===9)return 'x'.repeat(15000);
      if(number===57)return 'y'.repeat(512)+'beyondWidth';
      if(number===115)return 'SENTINEL.* test';
      if(number===211)return 'Sentinel.* second, sentinel.* third';
      return 'export const n = '+number;
    };
    const project=review=>{
      shared=review;
      return {id:++id,project:{name:'Parcel fixture',files:['src/main.ts','src/slow.ts','src/test.ts','empty.ts'],review,commit:review?'abc123abc123':''}};
    };
    window.go={main:{App:{
      ReviewOnly:async()=>location.search==='?review',
      Start:async()=>location.search==='?line'?{...project(false),focus:{path:'src/test.ts',line:174}}:
        location.search==='?missing'?{...project(false),focus:{path:'outside.ts',line:1}}:null,
      Choose:async review=>project(review),
      Reload:async (id,review)=>project(review),
      Close:async()=>window.calls.push('Closed'),
      Read:async(id,path,line)=>{
        const review=shared;
        const total=path==='empty.ts'?0:236;
        const offset=Math.floor((line-1)/100)*100;
        if(path==='src/slow.ts')await delay(450);
        const lines=Array.from({length:Math.min(total-offset,100)},(_,index)=>{
          const number=offset+index+1;
          const text=textAt(number);
          if(review)return {number,text,kind:'note',agent:'codex',note:{
            signature:'valid',contributor:'ai',inferred:number!==2&&number!==4,
            carried_from:[2,3].includes(number)?'83fe12ba'.repeat(5):''
          }};
          if(number===8)return {number,text,kind:'turn',agent:'codex',step:1,commit:'abc123ef'.repeat(5),request:'Use <b>backoff</b> for delivery',confidence:'exact'};
          return {number,text,kind:number===4?'human':'baseline',confidence:'exact'};
        });
        window.lastFile=path;
        return {id:++selection,source:{total,path,lines,edits:review?[]:[{agent:'codex',step:1,request:'Use <b>backoff</b> for delivery'}]}};
      },
      Find:async(id,page,query,exact)=>{
        if(query==='slow search') {await delay(420);return [133]}
        if(query==='changed')throw new Error('the file changed. Refresh it and try again');
        const fold=text=>exact?text:text.toLowerCase();
        return Array.from({length:236},(_,i)=>i+1).filter(n=>fold(textAt(n)).includes(fold(query)));
      },
      ReadMatch:async(id,page,line)=>window.go.main.App.Read(id,window.lastFile,line),
      Preview:async(...args)=>{
        window.calls.push(['preview',...args]);
        return {status:'clean',removed:1,restored:1,patch:'- old\n+ new'};
      },
      Handoff:async()=>({turns:[{step:1,request:'One request',paths:['src/main.ts']}],last_reply:'Delivered.'}),
      Memory:async(id,query)=>{
        if(query==='slow')await delay(350);
        return {status:'ready',memories:[{scope:'src/main.ts',content:'Memory '+query,source:'manual'}]};
      },
      ReviewMemory:async(id,page,days,offset)=>{
        window.calls.push(['decisions',id,page,days,offset]);
        if(shared)throw new Error('Unexpected private view');
        if(days===7)await delay(400);
        if(days===30)throw new Error('The index is unavailable');
        const sample=(n,kind)=>{
          const earlier={memory_id:'note-a-'+n,origin:'suggested',subject:'storage',predicate:'uses',object:'postgres',
            quote:'We use PostgreSQL for storage.',valid_from:1712294000000,recorded_at:1712294000000};
          const later={...earlier,memory_id:'note-b-'+n,object:'sqlite',valid_from:1752294000000,
            recorded_at:1752294000000,quote:'Only for tests. <img src="https://sentinel.invalid/">',caution:n===1};
          if(n===0)Object.assign(later,{origin:'extracted',fact_id:'fact-1'});
          if(n===2)return {kind:'change',reason:'The later note requests a replacement.',earlier,
            later:{...later,requested:true,quote:'Replace Postgres with SQLite for storage.'}};
          return {kind,reason:days===7?'Stale result':'Keep both until you check this exception.',earlier,later};
        };
        const items=page?[]:Array.from({length:offset?1:12},(_,n)=>sample(n+offset,n===0?'exception':'uncertain'));
        return {review_id:12,scope:page?window.lastFile:'project',read_only:true,local_only:true,source_verified:false,
          total:page?0:13,items,offset,notes:21,facts:3,stale_omitted:1,truncated:true,more:!page&&!offset};
      },
      CheckDecision:async(...args)=>{
        window.calls.push(['check',...args]);
        if(shared)throw new Error('Private action from shared review');
        const mode=window.decisionMode;
        if(mode==='slow')await delay(350);
        if(mode==='error')throw new Error('Refresh the comparison');
        if(mode==='no-source'||mode==='no-match')return {status:mode};
        return {status:'match',side:'later',step:1,path:window.lastFile,
          number:mode==='wrong-line'?9:8,commit:mode==='uncommitted'?'':'abc123ef'.repeat(5)};
      },
      Impact:async()=>({freshness:{state:'stale'},changed:[{name:'deliver',line:7,kind:'func',caller_count:1,
        callers:[{file:'src/test.ts',name:'test',line:18,evidence:'lexical'}],tests:[{test:'a',how:'calls it'}]}],
        tests:[{id:'a',name:'uses retry',file:'src/test.ts',line:7}]}),
    }}};
  });
  await desktop.goto(origin+'/index.html');
  const page=desktop;
  const see=selector=>page.locator(selector).first().waitFor({state:'visible'});
  const text=selector=>page.locator(selector).innerText();
  const click=selector=>page.locator(selector).first().click();
  const key=key=>page.keyboard.press(key);
  await see('#welcome');
  await click('#open');
  await see('#l8[aria-selected=true]');
  assert.match(await text('#details'),/<b>backoff<\/b>/);
  assert.equal(await page.locator('#code img, #details b').count(),0);
  await page.setViewportSize({width:940,height:620});
  const code=page.locator('#code'), tree=page.locator('#files');
  const width=await code.evaluate(b=>b.clientWidth);
  assert.ok(await code.evaluate(b=>b.scrollWidth>b.clientWidth));
  await click('#wrap');
  await see('#wrap[aria-pressed=true]');
  assert.ok(await code.evaluate(b=>b.scrollWidth===b.clientWidth));
  assert.equal(await page.locator('#l9 .codeText').textContent(),'x'.repeat(15000));
  await key('Control+b');
  assert.ok(await tree.isHidden());
  await see('#sidebar[aria-expanded=false]');
  assert.ok(await code.evaluate(b=>b.clientWidth)>width);
  await key('Control+p');
  assert.ok(await tree.isVisible());
  assert.ok(await page.locator('#filter').evaluate(b=>b===document.activeElement));
  await key('Escape');
  await key('Alt+z');
  await see('#wrap[aria-pressed=false]');
  assert.ok(await code.evaluate(b=>b.scrollWidth>b.clientWidth));
  await click('#sidebar');
  await click('#sidebar');
  await see('#sidebar[aria-expanded=true]');
  await see('#l8[aria-selected=true]');
  await page.setViewportSize({width:1400,height:870});
  await click('#details .primary');
  await see('#drawer .added');
  assert.match(await text('#drawer'),/No files changed/);
  assert.deepEqual(await page.evaluate(()=>window.calls[0]),['preview',1,1,1]);
  await key('Escape');
  await click('#details .outline');
  await see('dialog[open]');
  assert.match(await text('#dialog'),/Delivered/);
  await key('Escape');
  await page.waitForFunction(()=>!document.querySelector('#dialogBody').textContent);
  await click('#l4');
  assert.match(await text('#details'),/Human edit/);
  assert.equal(await page.locator('#details .primary').count(),0);
  await click('#l8');await click('#graph');await see('.locationLink');
  assert.match(await text('#details'),/stale/);
  await click('.locationLink');
  await see('#l18[aria-selected=true]');assert.match(await text('#path'),/test.ts/);
  await click('#back');await see('#l8[aria-selected=true]');await see('.locationLink');
  await click('#forward');await see('#l18[aria-selected=true]');
  await key('Control+g');
  await page.locator('#dialog input').fill('220');
  await key('Enter');
  await see('#l220[aria-selected=true]');assert.match(await text('#range'),/201–236/);
  await click('#prevPage');await see('#l200[aria-selected=true]');
  await click('#nextPage');await see('#l201[aria-selected=true]');
  await page.locator('#code').focus();await key('Home');await see('#l1[aria-selected=true]');
  await key('Control+f');
  await page.fill('#needle','sentinel');
  await see('#l8[aria-selected=true]');
  assert.equal(await text('#found'),'1 / 3');
  assert.equal(await page.locator('#l8 mark').textContent(),'sentinel');
  assert.equal(await page.locator('#code img').count(),0);
  await key('Enter');await see('#l115[aria-selected=true] mark');
  assert.equal(await text('#found'),'2 / 3');
  assert.equal(await page.locator('#needle').evaluate(e=>e===document.activeElement),true);
  await click('#next');await see('#l211[aria-selected=true] mark');
  assert.equal(await page.locator('#l211 mark').count(),2);
  assert.equal(await text('#found'),'3 / 3');
  await click('#next');await see('#l8[aria-selected=true] mark');
  await page.locator('#needle').focus();
  await key('Shift+Enter');await see('#l211[aria-selected=true] mark');
  await key('F3');await see('#l8[aria-selected=true] mark');
  await key('Shift+F3');await see('#l211[aria-selected=true] mark');
  await page.fill('#needle','sentinel.*');
  await page.waitForFunction(()=>document.querySelector('#found').textContent==='2 / 2');
  await click('#matchCase');
  await page.waitForFunction(()=>document.querySelector('#found').textContent==='1 / 1');
  assert.equal(await text('#l211 mark'),'sentinel.*');
  await page.fill('#needle','changed');await see('#notice');
  assert.match(await text('#notice'),/file changed/i);
  assert.equal(await page.locator('#next').isDisabled(),true);
  await page.fill('#needle','slow search');await page.waitForTimeout(185);
  await page.fill('#needle','n = 121');
  await see('#l121[aria-selected=true] mark');await page.waitForTimeout(440);
  await see('#l121[aria-selected=true] mark');
  await page.fill('#needle','beyondWidth');await see('#l57[aria-selected=true] mark');
  const inView=()=>page.waitForFunction(()=>{
    const box=document.querySelector('#code').getBoundingClientRect();
    const selected=document.querySelector('.row[aria-selected=true]');
    if(!selected?.querySelector('mark'))return false;
    const left=selected.querySelector('.gutter').getBoundingClientRect().right;
    const hit=selected.querySelector('mark').getBoundingClientRect();
    return hit.top>=box.top&&hit.bottom<=box.bottom&&hit.left>=left&&hit.right<=box.right;
  });
  await inView();
  await page.setViewportSize({width:1400,height:890});
  await page.fill('#needle','n = 218');await see('#l218[aria-selected=true] mark');
  await page.setViewportSize({width:940,height:620});
  await inView();
  await page.fill('#needle','sentinel');
  await see('#l8[aria-selected=true] mark');
  await key('Shift+Enter');
  await see('#l211[aria-selected=true] mark');
  await click('#previous');await see('#l8[aria-selected=true] mark');
  await key('Escape');
  assert.equal(await page.locator('#code mark').count(),0);
  assert.equal(await page.locator('#l8 .codeText').textContent(),'<img src="https://sentinel.invalid/" alt="quoted">');
  await click('#brain');
  const input=page.locator('#details input');
  await input.fill('slow');await key('Enter');await input.fill('latest');await key('Enter');
  await page.waitForTimeout(480);assert.match(await text('#details'),/Memory latest/);
  await click('#reviewMemory');await see('.memoryReview .reviewPair');
  assert.match(await text('.reviewDetail'),/Possible exception/);
  assert.doesNotMatch(await text('.reviewTitle'),/→/);
  assert.match(await text('.reviewDetail'),/<img src=/);
  assert.equal(await page.locator('#dialog img').count(),0);
  assert.match(await text('.reviewWarnings'),/Input limit reached/);
  assert.match(await text('.reviewWarnings'),/evidence changed/);
  assert.equal(await page.evaluate(()=>window.calls.some(c=>c[0]==='check')),false);
  await click('.checkDecision');await see('.codeMatch');
  const checked=await page.evaluate(()=>window.calls.find(c=>c[0]==='check'));
  assert.equal(checked[1],1);
  assert.ok(Number.isSafeInteger(checked[2])&&checked[2]>=1);
  assert.deepEqual(checked.slice(3),[12,0,8]);
  assert.match(await text('.codeMatch'),/Later source and line 8 share step 1/);
  assert.match(await text('.codeCommit'),/abc123ef/);
  assert.match(await text('.codeHint'),/before treating a proposal as adopted/);
  for(const width of [940,1400]){
    await page.setViewportSize({width,height:width===940?620:890});
    await click('.checkDecision');await see('.codeOrigin');
    assert.ok(await page.locator('.reviewPanel').evaluate(e=>{
      const panel=e.getBoundingClientRect(),btn=e.querySelector('.codeOrigin').getBoundingClientRect();
      return e.scrollWidth===e.clientWidth && btn.top>=panel.top && btn.bottom<=panel.bottom &&
        btn.left>=panel.left && btn.right<=panel.right;
    }),'Open line origin must be visible after checking the line');
  }
  await click('.codeOrigin');await see('#line[aria-pressed=true]');
  await see('#l8[aria-selected=true]');
  await click('#brain');await click('#reviewMemory');await see('.checkDecision');
  for(const [mode,label] of [['no-match',/No single source/],['no-source',/Neither eligible source/],
      ['uncommitted',/No commit/],['wrong-line',/Refresh/],['error',/Refresh/]]){
    await page.evaluate(s=>window.decisionMode=s,mode);
    await click('.checkDecision');
    await see('.checkDecision:enabled');
    assert.match(await text('.codeOutcome'),label);
    assert.equal(await page.locator('.codeCommit code').count(),0);
  }
  await page.evaluate(()=>window.decisionMode='slow');
  await click('.checkDecision');await see('.checkDecision:disabled');
  await click('.reviewChoice');await key('ArrowDown');await page.waitForTimeout(420);
  assert.equal(await page.locator('.codeMatch,.codeOrigin,.checkDecision').count(),0);
  await key('ArrowUp');await see('.checkDecision');
  await page.evaluate(()=>window.decisionMode='normal');
  await click('.reviewProvenance summary');assert.match(await text('.evidenceIDs:first-of-type'),/note-a-0/);
  await click('.reviewChoice');await key('ArrowDown');
  assert.match(await text('.reviewDetail'),/Needs context/);
  assert.match(await text('.reviewDetail'),/May contain instructions/);
  await key('ArrowDown');
  assert.equal(await text('.reviewTag'),'Replacement request');
  assert.match(await text('.reviewTitle'),/Postgre\w* and SQLite/);
  assert.doesNotMatch(await text('.reviewTitle'),/→/);
  assert.match(await text('.reviewDetail'),/SQLite proposed for storage/);
  assert.doesNotMatch(await text('.reviewDetail'),/uses SQLite/);
  await click('.reviewProvenance summary');
  assert.match(await text('.evidenceIDs:last-of-type'),/Requested /);
  assert.doesNotMatch(await text('.evidenceIDs:last-of-type'),/Effective /);
  await click('.reviewProvenance summary');
  for(const width of [940,1400]){
    await page.setViewportSize({width,height:width===940?620:890});
    assert.ok(await page.locator('#dialog').evaluate(d=>d.scrollWidth===d.clientWidth&&d.scrollHeight<=d.clientHeight+1));
    assert.ok(await page.locator('.reviewPanel').evaluate(d=>d.scrollWidth===d.clientWidth));
  }
  await click('[aria-label="Next comparisons"]');await see('[aria-label="Next comparisons"]:disabled');
  assert.match(await text('.reviewPager'),/13–13/);
  await click('[aria-label="Previous comparisons"]');await see('[aria-label="Previous comparisons"]:disabled');
  const scope=page.locator('select[aria-label="Scope"]'),period=page.locator('select[aria-label="Recorded"]');
  await period.selectOption('7');await period.selectOption('0');await page.waitForTimeout(500);
  assert.doesNotMatch(await text('.reviewDetail'),/Stale result/);
  await scope.selectOption('file');await see('.reviewColumns .blank');
  assert.match(await text('.reviewColumns'),/No comparisons in this scope/);
  await period.selectOption('30');await see('.reviewColumns .blank');
  assert.match(await text('.reviewColumns'),/index is unavailable/);
  await period.selectOption('7');await key('Escape');
  await page.waitForTimeout(450);assert.equal(await text('#dialogBody'),'');
  await page.setViewportSize({width:940,height:620});
  await click('[data-path="src/slow.ts"]');await click('[data-path="src/main.ts"]');
  await page.waitForTimeout(550);assert.match(await text('#path'),/main.ts/);
  await key('Control+f');await page.fill('#needle','slow search');await page.waitForTimeout(175);
  await click('#shared');await see('#shared[aria-pressed=true]');await page.waitForTimeout(450);
  assert.equal(await page.locator('#reviewMemory,.reviewQuote,.checkDecision,.codeOrigin').count(),0);
  assert.ok(await page.locator('#findBar').isHidden());
  assert.equal(await page.locator('#needle').inputValue(),'');
  assert.equal(await page.locator('#code mark').count(),0);
  assert.equal(await page.locator('#matchCase').getAttribute('aria-pressed'),'false');
  await click('#l1');
  assert.match(await text('#details'),/inferred.*based on timing/is);
  assert.doesNotMatch(await text('#details'),/after a merge/);
  await click('#l2');
  assert.match(await text('#details'),/inferred.*83fe12b.*after a merge/is);
  assert.doesNotMatch(await text('#details'),/based on timing/);
  await click('#l3');
  assert.match(await text('#details'),/after a merge.*based on timing/is);
  await click('#l4');
  assert.match(await text('#details'),/shared claim/i);
  assert.doesNotMatch(await text('#details'),/inferred|after a merge|based on timing/i);
  assert.doesNotMatch(await text('#details'),/backoff|Delivered|Memory latest/);
  assert.equal(await page.locator('#graph').isVisible(),false);
  await key('Control+k');
  assert.doesNotMatch(await text('#dialogBody'),/Revert|Memory|Related code|Review decisions/i);
  await key('Escape');
  await click('#theme');
  assert.equal(await page.locator('html.dark').count(),1);
  await page.setViewportSize({width:940,height:620});
  assert.ok(await page.evaluate(()=>document.body.scrollWidth<=innerWidth));
  await click('#local');await click('[data-path="empty.ts"]');await see('#code .blank');
  assert.match(await text('#code'),/Empty file/);
  await key('Control+w');await see('#welcome');
  assert.equal(await text('#tree'),'');
  await desktop.goto(origin+'/index.html?review');
  await see('#welcome');
  await click('#open');await see('#shared[aria-pressed=true]');
  await click('#wrap');
  await see('#wrap[aria-pressed=true]');
  await key('Control+b');
  assert.ok(await tree.isHidden());
  await see('#shared[aria-pressed=true]');
  await key('Control+f');await page.fill('#needle','SENTINEL.*');
  await see('#l115[aria-selected=true] mark');
  assert.equal(await text('#found'),'1 / 2');
  await key('Escape');
  await key('Control+p');
  await see('#files');
  await key('Escape');
  assert.equal(await page.locator('#local').isVisible(),false);
  assert.doesNotMatch(await text('body'),/Delivered|One request|Use <b>backoff/);
  await key('Control+w');await see('#welcome');
  await key('Control+o');await see('#shared[aria-pressed=true]');
  await desktop.goto(origin+'/index.html?line');
  await see('#l174[aria-selected=true]');assert.match(await text('#path'),/test.ts/);
  await key('Control+p');await page.fill('#filter','main.ts:0');
  assert.match(await text('#tree'),/Invalid line/);
  await page.fill('#filter','src/main.ts:132');await key('Enter');
  await see('#l132[aria-selected=true]');assert.match(await text('#path'),/main.ts/);
  await key('Alt+ArrowLeft');await see('#l174[aria-selected=true]');
  await desktop.goto(origin+'/index.html?missing');await see('#code .blank');
  assert.match(await text('#code'),/File unavailable/);
  assert.equal(await page.locator('#code [aria-selected]').count(),0);
  assert.deepEqual(errors,[]);assert.deepEqual(requests,[]);
  console.log('UI checks passed for preview, handoff, human edits, file and line jumps, wrapping, sidebar, search, stale replies, shared review, commands, theme, empty files and close.');
} finally {
  await browser.close();
}
