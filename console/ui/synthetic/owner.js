const el = id => document.getElementById(id)
const statusLine = document.querySelector('[role=status]')
let csrf = ''
const attempts = new Map()
async function call(path, body, headers={}) {
  if (body) {
    const text = JSON.stringify(body)
    if (!attempts.has(text)) attempts.set(text,crypto.randomUUID())
    headers['Idempotency-Key'] = attempts.get(text)
  }
  const res = await fetch(path,{method:'POST',headers:{...headers,'X-CSRF-Token':csrf},body:JSON.stringify(body),redirect:'error'})
  if (!res.ok) throw Error()
  if (path==='/logout') return location.replace('/')
  if (path==='/session') {
    csrf = res.headers.get('X-CSRF-Token')
    el('login').hidden = true
    el('workspace').hidden = false
    return '已登录'
  }
  const data = await res.json()
  if (data.items) {
    for (const item of data.items) {
      const li = document.createElement('li')
      li.textContent = (item.name || item.principal_id) + ' · ' + item.id
      el('items').append(li)
    }
    return data.next_cursor ? '仅显示前 25 项' : '列表已更新'
  }
  if (data.name) el('org').value = data.id
  return '已创建 · ' + data.id
}
const actions = {
  enter:()=>{const key=el('ticket').value; el('ticket').value=''; return call('/session',undefined,{'X-Login-Ticket':key})},
  create:()=>call('/owner/organizations/create',{name:el('name').value,kind:'agency'}),
  add:()=>call('/owner/memberships/create',{organization_id:el('org').value,principal_id:el('person').value}),
  list:()=>call('/owner/organizations/list'),
  members:()=>call('/owner/memberships/list'),
  logout:()=>call('/logout')
}
for (const [id,action] of Object.entries(actions)) {
  el(id).onclick = async () => {
    const controls = document.querySelectorAll('input,button')
    controls.forEach(x=>x.disabled=true)
    el('items').replaceChildren()
    statusLine.textContent='正在核验…'
    try { statusLine.textContent = await action() }
    catch { statusLine.textContent='未确认，请检查权限或输入' }
    finally { controls.forEach(x=>x.disabled=false) }
  }
}
