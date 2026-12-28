const el = id => document.getElementById(id)
const statusLine = document.querySelector('[role=status]')
let csrf = '', version
async function act(action) {
  const headers = {'X-CSRF-Token': csrf}
  if (action === 'session') {
    headers['X-Login-Ticket'] = el('ticket').value
    el('ticket').value = ''
  }
  if (action === 'publish') headers['X-Placement-Version'] = String(version)
  version = undefined
  el('publish').disabled = true
  el('name').textContent = ''
  statusLine.textContent = '正在核验…'
  const res = await fetch('/' + action, {method:'POST',headers,redirect:'error'})
  if (!res.ok) throw Error()
  if (action === 'logout') return location.replace('/')
  if (action === 'session') {
    csrf = res.headers.get('X-CSRF-Token')
    el('login').hidden = true
    el('workspace').hidden = false
    return act('placement')
  }
  const data = await res.json()
  if (action === 'publish') {
    if (res.status !== 202 || data.publish_status !== 'pending') throw Error()
    statusLine.textContent = '已进入投递队列，尚未确认生效'
    return
  }
  if (!Number.isSafeInteger(data.version) || data.version < 1) throw Error()
  version = data.version
  el('name').textContent = data.name + ' · v' + version
  el('publish').disabled = data.published_version === version
  statusLine.textContent = '已核验自有广告位'
}
for (const [id,action] of Object.entries({enter:'session',refresh:'placement',publish:'publish',logout:'logout'})) {
  el(id).onclick = async () => {
    const buttons = [...document.querySelectorAll('button:enabled')].filter(b => b.id !== 'publish')
    buttons.forEach(b => b.disabled = true)
    try { await act(action) }
    catch { statusLine.textContent = action === 'publish' ? '发布未确认，请刷新核对' : '权限或服务不可用' }
    finally { buttons.forEach(b => b.disabled = false) }
  }
}
