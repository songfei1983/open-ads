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
  let body
  if (action === 'private/upload') {
    body = el('image').files[0]
    if (!body || body.size > 10485760) throw Error()
    headers['Idempotency-Key'] = uploadKey
  } else if (action.startsWith('private/')) {
    headers['X-Draft-ID'] = el('draft').value
    headers['X-Asset-ID'] = el('asset').value
    headers['Idempotency-Key'] = el('request').value
  }
  const response = await fetch('/'+action,{method:'POST',headers,body,redirect:'error'})
  if (!response.ok) throw Error()
  if (action === 'logout') return location.replace('/')
  if (action === 'session') {
    csrf = response.headers.get('X-CSRF-Token')
    const role = response.headers.get('X-Workspace')
    el('role').textContent = roles[role]
    const allowed = response.headers.get('X-Private-Publication') === 'paused'
    el('release').hidden = !allowed
    el('locked').hidden = allowed
    if (allowed) el('request').value = crypto.randomUUID().replaceAll('-','')
    el('login').hidden = true
    el('workspace').hidden = false
    el('tools').hidden = !['advertiser_operator','agency_operator'].includes(role)
    if (!el('tools').hidden) el('scope').textContent = '广告主 ID · ' + response.headers.get('X-Advertiser-ID')
    message.textContent = '每次操作均需实时核权'
    return
  }
  const draft = await response.json()
  if (action === 'private/upload') {
    el('asset').value = draft.id
    message.textContent = '已私有登记，尚未确认审核'
    return
  }
  if (action.startsWith('private/')) {
    if (draft.status !== 'recorded' || !draft.event_id) throw Error()
    message.textContent = '暂停版本已登记 · ' + draft.event_id
    return
  }
  if (!draft.id || draft.status !== 'paused' || draft.publish_status !== 'draft') throw Error()
  el('draft').value = draft.id
  el('result').textContent = '暂停草稿 · ' + draft.starts_at
  message.textContent = '草稿读取成功，发布状态请回查'
}
let uploadKey
el('image').onchange = () => { uploadKey = crypto.randomUUID().replaceAll('-',''); el('asset').value = '' }
for (const [id,action] of Object.entries({upload:'private/upload',submit:'private/publish',receipt:'private/receipt',enter:'session',create:'draft/create',read:'draft',logout:'logout'})) {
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
