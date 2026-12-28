const el = id => document.getElementById(id)
const message = document.querySelector('[role=status]')
const roles = {advertiser_operator:'广告主 · 本组织', agency_operator:'代理商 · 已分配广告主', finance:'财务 · 无投放权限'}
let csrf = '', attempt
async function act(action) {
  const headers = {'X-CSRF-Token':csrf}
  if (action === 'session') {
    headers['X-Login-Ticket'] = el('ticket').value
    el('ticket').value = ''
  } else if (action === 'draft/create') {
    const start = new Date(el('start').value + 'Z').toISOString()
    if (attempt?.start !== start) attempt = {start,key:crypto.randomUUID().replaceAll('-','')}
    headers['Idempotency-Key'] = attempt.key
    headers['X-Start'] = start
  } else if (action === 'draft') {
    headers['X-Draft-ID'] = el('draft').value
  }
  const response = await fetch('/'+action,{method:'POST',headers,redirect:'error'})
  if (!response.ok) throw Error()
  if (action === 'logout') return location.replace('/')
  if (action === 'session') {
    csrf = response.headers.get('X-CSRF-Token')
    const role = response.headers.get('X-Workspace')
    el('role').textContent = roles[role]
    el('login').hidden = true
    el('workspace').hidden = false
    el('tools').hidden = !['advertiser_operator','agency_operator'].includes(role)
    if (!el('tools').hidden) el('scope').textContent = '广告主 ID · ' + response.headers.get('X-Advertiser-ID')
    message.textContent = '每次操作均需实时核权'
    return
  }
  const draft = await response.json()
  if (!draft.id || draft.status !== 'paused' || draft.publish_status !== 'draft') throw Error()
  el('draft').value = draft.id
  el('result').textContent = '暂停草稿 · ' + draft.starts_at
  message.textContent = '未发布'
}
for (const [id,action] of Object.entries({enter:'session',create:'draft/create',read:'draft',logout:'logout'})) {
  el(id).onclick = async () => {
    const controls = [...document.querySelectorAll('input,button:enabled')]
    controls.forEach(item => item.disabled=true)
    el('result').textContent = ''
    message.textContent = '正在核验…'
    try { await act(action) }
    catch { message.textContent = '请求未确认，请核对输入、权限或服务状态' }
    finally { controls.forEach(item => item.disabled=false) }
  }
}
