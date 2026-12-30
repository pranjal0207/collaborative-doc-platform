// Calls go to /api on this origin; next.config.mjs forwards them to the gateway.
export async function api(method, path, token, body) {
  const res = await fetch('/api' + path, {
    method,
    headers: token ? { Authorization: `Bearer ${token}` } : {},
    body: body && JSON.stringify(body),
  });
  const text = await res.text();
  if (!res.ok) throw Object.assign(new Error(text.trim() || res.statusText), { status: res.status });
  return text ? JSON.parse(text) : {};
}
