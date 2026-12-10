// devci's layer on dagbump's graph page: each repo's CI on its units, two filters, a Fetch button,
// and a poll of /tree.json every 5 seconds.
document.head.insertAdjacentHTML('beforeend', `<style>
  .ci-dot { stroke: #fff; stroke-width: 1.5; }
  .ci-passed { fill: #16a34a; } .ci-failed, .ci-error { fill: #dc2626; }
  .ci-busy { fill: #d97706; } .ci-none { fill: #d1d5db; }
  td.ci span { display: inline-block; margin-right: 6px; }
  .st-passed { color: #15803d; } .st-failed, .st-error { color: #b91c1c; } .st-busy { color: #b45309; }
  header button { font: inherit; padding: 3px 10px; border: 1px solid var(--line); border-radius: 6px;
    background: var(--panel); color: var(--text); cursor: pointer; }
  header a { color: var(--accent); }
</style>`);

let ci = DATA.ci || {};
const unfinished = s => s === 'waiting' || s === 'queued' || s === 'running';
// mainState is what a unit's dot and CI cell show: busy while anything runs, else the newest
// main run's state.
function mainState(r) {
  if (!r) return '';
  if (r.in_flight.length) return 'busy';
  return r.main ? r.main.state : 'none';
}
const runLink = (run, text) => h('a', {href: '/runs/' + run.id}, text || '#' + run.id);
const prLink = p => h('a', {href: p.url}, '#' + p.number + ' ' + p.title);

function dots() {
  for (const g of document.querySelectorAll('#graph .node')) {
    g.querySelector('.ci-dot')?.remove();
    const r = ci[g.dataset.name];
    if (!r) continue;
    const st = mainState(r);
    const c = document.createElementNS('http://www.w3.org/2000/svg', 'circle');
    c.setAttribute('class', 'ci-dot ci-' + st);
    c.setAttribute('cx', g.querySelector('rect.box').getAttribute('width') - 12);
    c.setAttribute('cy', 12);
    c.setAttribute('r', 6);
    const t = document.createElementNS('http://www.w3.org/2000/svg', 'title');
    t.textContent = r.repo + ': ' + (st === 'busy' ? r.in_flight.length + ' running' : st === 'none' ? 'no main run' : 'main ' + st);
    c.append(t);
    g.append(c);
  }
}

function ciCell(u, td) {
  const r = ci[u.name];
  td.replaceChildren();
  if (!r) { td.textContent = '-'; return; }
  if (r.main) td.append(h('span', {class: 'st-' + r.main.state}, runLink(r.main, 'main ' + r.main.state)));
  if (r.in_flight.length) td.append(h('span', {class: 'st-busy'}, r.in_flight.length + ' running'));
  if (r.open_prs.length) td.append(h('span', {}, r.open_prs.length + ' open PR' + (r.open_prs.length > 1 ? 's' : '')));
  if (r.unreleased_prs.length) td.append(h('span', {}, r.unreleased_prs.length + ' to release'));
  if (!r.watched) td.append(h('span', {class: 'empty'}, 'not watched'));
}

// This runs before the page's own script defines h(), so the header cell is made by hand. Hooks
// run later, once h() exists.
const th = document.createElement('th');
th.dataset.k = 'ci';
th.textContent = 'CI';
document.querySelector('#tbl thead tr').append(th);
hooks.rowVal.ci = u => ({failed: 0, error: 0, busy: 1, passed: 2, none: 3})[mainState(ci[u.name])] ?? 4;
hooks.row.push((u, tr) => { const td = h('td', {class: 'ci'}); ciCell(u, td); tr.append(td); });

// The CI section goes above Depends on, before the dagbump details.
hooks.panel.push((u, panel) => {
  const el = document.createDocumentFragment();
  ciSection(u, el);
  panel.insertBefore(el, panel.querySelector('h3'));
});
function ciSection(u, el) {
  const r = ci[u.name];
  if (!r) {
    el.append(h('h3', {}, 'CI'), h('p', {class: 'empty'}, 'devci has no runs for this repo.'));
    return;
  }
  el.append(...[h('h3', {}, 'CI'),
    h('p', {}, r.watched ? ['devci watches ', h('code', {}, r.branch)] : h('span', {class: 'empty'}, 'devci runs pushes here but doesn\'t watch the default branch.')),
    h('p', {}, 'Main: ', r.main ? [runLink(r.main), ' ', h('span', {class: 'st-' + r.main.state}, r.main.state), ' ', h('code', {}, r.main.sha.slice(0, 12))] : 'no run'),
    r.heavy ? h('p', {}, 'Heavy: ', runLink(r.heavy), ' ', h('span', {class: 'st-' + r.heavy.state}, r.heavy.state), ' on ', h('code', {}, r.heavy.branch)) : null,
    h('h3', {}, 'In flight'), list(r.in_flight, x => [runLink(x), ' ', x.branch, ' ', h('span', {class: 'st-busy'}, x.state)], 'nothing running'),
    h('h3', {}, 'Open PRs'), list(r.open_prs, prLink, r.watched ? 'none' : 'devci reads PRs only for watched repos'),
    h('h3', {}, 'Merged, not released'), list(r.unreleased_prs, prLink, r.watched ? 'none' : '-'),
    r.pipeline_err ? h('p', {class: 'empty'}, 'GitHub: ' + r.pipeline_err) : null,
    h('p', {}, h('a', {href: '/?repo=' + encodeURIComponent(r.repo)}, 'all runs'), ' · ', h('a', {href: '/pipeline'}, 'pipeline'))].filter(x => x));
}

const fFail = document.getElementById('f-fail'), fBusy = document.getElementById('f-busy');
hooks.filter.push(u => !fFail.checked || ['failed', 'error'].includes(mainState(ci[u.name])));
hooks.filter.push(u => !fBusy.checked || mainState(ci[u.name]) === 'busy');
hooks.filtering = () => fFail.checked || fBusy.checked;
[fFail, fBusy].forEach(el => el.addEventListener('input', () => applyFilter()));

const built = document.getElementById('built'), fetchBtn = document.getElementById('fetch');
function status(d) {
  const at = d.built ? new Date(d.built).toLocaleTimeString() : 'never';
  built.textContent = d.fetching ? 'fetching…' : d.error ? 'graph error: ' + d.error : 'graph read at ' + at;
  fetchBtn.disabled = d.fetching;
}
fetchBtn.onclick = async () => {
  fetchBtn.disabled = true;
  await fetch('/tree/fetch', {method: 'POST', headers: {'Content-Type': 'application/json'}, body: '{}'});
  status({...DATA, fetching: true});
};

// A rebuilt graph can move units, so the page reloads for it, keeping the selected unit.
async function poll() {
  try {
    const d = await (await fetch('/tree.json')).json();
    if (d.built !== DATA.built && !d.fetching) {
      location.hash = selected ? 'u=' + encodeURIComponent(selected) : '';
      location.reload();
      return;
    }
    ci = d.ci || {};
    status(d);
    dots();
    for (const tr of document.querySelectorAll('#tbl tbody tr')) ciCell(byName[tr.dataset.name], tr.querySelector('td.ci'));
    applyFilter();
    if (selected) select(selected, false);
  } catch (e) {
    built.textContent = 'devci isn\'t answering';
  }
}
addEventListener('DOMContentLoaded', () => {
  dots();
  status(DATA);
  const m = location.hash.match(/^#u=(.+)$/);
  if (m && byName[decodeURIComponent(m[1])]) select(decodeURIComponent(m[1]), true);
  setInterval(poll, 5000);
});
