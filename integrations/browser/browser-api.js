// Both confirmation pages use the same narrowly scoped, one-link API.
export async function submitLink(url, bearer) {
  const response = await fetch('http://127.0.0.1:17890/api/browser', {
    method:'POST', credentials:'omit', cache:'no-store', referrerPolicy:'no-referrer', redirect:'error',
    headers:{Authorization:'Bearer '+bearer, 'Content-Type':'application/json'},
    signal:AbortSignal.timeout(10000), body:JSON.stringify({url}),
  })
  return response.status
}
