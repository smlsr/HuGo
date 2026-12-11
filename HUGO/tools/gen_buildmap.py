"""plan/BUILD_MAP.html — self-contained tracker (start-now rule identical to next.py)."""
import json, sys, pathlib
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L
def main():
    s = json.load(open(L.ROOT / "plan" / "schedule.json")); g = json.load(open(L.ROOT / "plan" / "graph.json"))
    data = {"cap": s["cap"], "span": s["makespanHours"], "crit": s["criticalPathHours"], "tickets": s["tickets"],
            "edges": [[e["src"], e["dst"], e["provides"]] for e in g["edges"]], "gates": ["G0-GATE", "G-SEED", "G-API", "G-VERIFY"]}
    html = """<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>HUGO build map</title>
<style>
:root{--bg:#0f1115;--card:#171b25;--line:#262b38;--tx:#e8eaf0;--mu:#9aa3b8;--infra:#5b8def;--svc:#39b37a;--ui:#d99a2b;--verify:#c15fd0}
@media(prefers-color-scheme:light){:root{--bg:#f6f7fa;--card:#fff;--line:#d9dde6;--tx:#161a22;--mu:#5b6478}}
*{box-sizing:border-box}body{margin:0;font:14px/1.45 system-ui,sans-serif;background:var(--bg);color:var(--tx)}
header{padding:16px 20px;border-bottom:1px solid var(--line)}h1{font-size:18px;margin:0}h2{font-size:14px;margin:0 0 8px}
.wrap{padding:16px 20px;display:grid;gap:16px}.card{background:var(--card);border:1px solid var(--line);border-radius:10px;padding:14px;overflow:auto}
.kpi{display:flex;gap:24px;flex-wrap:wrap}.kpi b{font-size:20px;display:block}.mu{color:var(--mu)}
table{border-collapse:collapse;width:100%}td,th{border-bottom:1px solid var(--line);padding:5px 8px;text-align:left;white-space:nowrap}td.s{white-space:normal}
button,input,textarea{font:inherit;background:var(--bg);color:var(--tx);border:1px solid var(--line);border-radius:6px;padding:4px 8px}
.tag{display:inline-block;border-radius:4px;padding:0 6px;color:#fff;font-size:12px}.infra{background:var(--infra)}.svc{background:var(--svc)}.ui{background:var(--ui)}.verify{background:var(--verify)}
.tl{position:relative;min-width:1400px}.row{position:relative;height:20px;border-bottom:1px solid var(--line)}.bar{position:absolute;top:2px;height:16px;border-radius:3px;font-size:9px;color:#fff;overflow:hidden;padding-left:2px;cursor:pointer}
.bar.m{opacity:.35}.bar.r{outline:2px solid var(--tx)}.bar.c{box-shadow:inset 0 0 0 1px #000}
progress{width:160px}#drawer{position:fixed;right:0;top:0;bottom:0;width:min(460px,100%);background:var(--card);border-left:1px solid var(--line);padding:16px;overflow:auto;display:none}
</style></head><body><header><h1>HUGO build map</h1><div class="mu">Mark tickets started or merged; the start-now list uses the same rule as tools/next.py: every blocker merged, a free agent, critical path first. State is saved in this browser.</div></header>
<div class="wrap">
<div class="card kpi" id="kpi"></div>
<div class="card"><h2>Start now</h2><div id="now"></div></div>
<div class="card"><h2>Gates</h2><div id="gates"></div></div>
<div class="card"><h2>Agent timeline (planned)</h2><div class="tl" id="tl"></div></div>
<div class="card"><h2>Merged list (copy or paste)</h2><textarea id="ml" rows="3" style="width:100%"></textarea><br><button id="apply">Apply pasted list</button> <button id="reset">Reset</button></div>
<div class="card"><h2>Tickets</h2><input id="q" placeholder="Search id, lane, summary" style="width:320px"><table id="tb"></table></div>
</div><div id="drawer"></div>
<script>
const D=__DATA__;const T=D.tickets,byId=Object.fromEntries(T.map(t=>[t.id,t]));
let st={};try{st=JSON.parse(localStorage.getItem('hugo-map')||'{}')}catch(e){}
const save=()=>{try{localStorage.setItem('hugo-map',JSON.stringify(st))}catch(e){}};
const merged=id=>st[id]==='m',running=id=>st[id]==='r';
function ready(){const run=T.filter(t=>running(t.id)).length;return T.filter(t=>!st[t.id]&&t.blockedBy.every(merged)).sort((a,b)=>(b.critical-a.critical)||(a.slack-b.slack)||(a.start-b.start)).map((t,i)=>({t,go:i<D.cap-run}))}
function esc(s){return String(s).replace(/[&<>"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]))}
function render(){
 const m=T.filter(t=>merged(t.id)).length,r=T.filter(t=>running(t.id)).length;
 kpi.innerHTML=`<div><b>${T.length}</b>tickets</div><div><b>${m}</b>merged</div><div><b>${r}</b>running</div><div><b>${D.cap}</b>agents</div><div><b>${D.span.toFixed(0)} h</b>planned makespan</div><div><b>${D.crit} h</b>critical path</div>`;
 const rd=ready();now.innerHTML=rd.length?'<table>'+rd.slice(0,40).map(x=>`<tr><td>${x.go?'START':'queued'}</td><td><a href="#" data-id="${x.t.id}">${x.t.id}</a></td><td><span class="tag ${x.t.phase}">${x.t.lane}</span></td><td>${x.t.size}</td><td>${x.t.critical?'critical':''}</td><td class="s">${esc(x.t.summary)}</td><td><button data-s="r" data-id="${x.t.id}">started</button></td></tr>`).join('')+'</table>':'<span class="mu">Nothing ready: wait for a merge.</span>';
 gates.innerHTML=D.gates.map(gid=>{const anc=new Set();(function w(i){byId[i].blockedBy.forEach(b=>{if(!anc.has(b)){anc.add(b);w(b)}})})(gid);const a=[...anc],d=a.filter(merged).length;return `<div>${gid} <progress max="${a.length}" value="${d}"></progress> ${d}/${a.length} ${merged(gid)?'· passed':''}</div>`}).join('');
 const sx=1300/D.span;let h='';for(let a=1;a<=D.cap;a++){h+=`<div class="row">`+T.filter(t=>t.agent===a).map(t=>`<div class="bar ${t.phase} ${merged(t.id)?'m':''} ${running(t.id)?'r':''} ${t.critical?'c':''}" data-id="${t.id}" title="${t.id}" style="left:${t.start*sx}px;width:${Math.max(3,(t.end-t.start)*sx-1)}px;background:var(--${t.phase})">${t.id}</div>`).join('')+'</div>'}tl.innerHTML=h;
 const qq=q.value.toLowerCase();tb.innerHTML='<tr><th>id</th><th>lane</th><th>rel</th><th>size</th><th>lvl</th><th>state</th><th>summary</th><th></th></tr>'+T.filter(t=>!qq||(t.id+t.lane+t.summary).toLowerCase().includes(qq)).map(t=>`<tr><td><a href="#" data-id="${t.id}">${t.id}</a></td><td><span class="tag ${t.phase}">${t.lane}</span></td><td>${t.release}</td><td>${t.size}</td><td>${t.level}</td><td>${merged(t.id)?'merged':running(t.id)?'running':t.blockedBy.every(merged)?'ready':'blocked'}</td><td class="s">${esc(t.summary)}</td><td><button data-s="r" data-id="${t.id}">started</button> <button data-s="m" data-id="${t.id}">merged</button> <button data-s="" data-id="${t.id}">clear</button></td></tr>`).join('');
 ml.value=T.filter(t=>merged(t.id)).map(t=>t.id).join(',');
}
function drawer(id){const t=byId[id];const why=Object.fromEntries(D.edges.filter(e=>e[1]===id).map(e=>[e[0],e[2]]));
 drawer_.innerHTML=`<button id="x">close</button><h2 style="margin-top:12px">${t.id}</h2><p>${esc(t.summary)}</p><p class="mu">${t.lane} · ${t.phase} · ${t.release} · ${t.size} · level ${t.level} · agent ${t.agent} · h+${t.start.toFixed(0)} → h+${t.end.toFixed(0)} · slack ${t.slack}${t.critical?' · critical':''}</p><b>Blocked by</b><table>${t.blockedBy.map(b=>`<tr><td><a href="#" data-id="${b}">${b}</a></td><td>${merged(b)?'merged':'open'}</td><td class="s">${esc(why[b]||'')}</td></tr>`).join('')||'<tr><td>none</td></tr>'}</table><b>Unblocks</b><p>${t.unblocks.map(b=>`<a href="#" data-id="${b}">${b}</a>`).join(', ')||'none'}</p><b>Locks</b><p>${t.locks.map(esc).join('<br>')}</p><b>Screens</b><p>${t.screens.map(s=>`<a href="../ui/screens/${s}.html">${s}</a>`).join('<br>')||'none'}</p><p class="mu">Start prompt: Implement ${t.id}</p>`;
 drawer_.style.display='block'}
const drawer_=document.getElementById('drawer');
document.addEventListener('click',e=>{const el=e.target.closest('[data-id]');if(e.target.id==='x'){drawer_.style.display='none';return}
 if(e.target.id==='reset'){st={};save();render();return}
 if(e.target.id==='apply'){st={};ml.value.split(/[\\s,]+/).filter(x=>byId[x]).forEach(x=>st[x]='m');save();render();return}
 if(!el)return;e.preventDefault();const id=el.dataset.id;if(el.dataset.s!==undefined){if(el.dataset.s)st[id]=el.dataset.s;else delete st[id];save();render()}else drawer(id)});
q.addEventListener('input',render);render();
</script></body></html>"""
    (L.ROOT / "plan" / "BUILD_MAP.html").write_text(html.replace("__DATA__", json.dumps(data, separators=(",", ":"))))
    print("buildmap ok")
if __name__ == "__main__": main()
