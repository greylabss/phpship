// Same-origin proxy to the Go API. A route handler (not a rewrite) so the
// Go address stays a runtime setting: PHPSHIP_API_URL at `next start`.

const PASS_HEADERS = ["content-type", "accept", "x-csrf-token", "cookie"];

async function proxy(req: Request, params: Promise<{ path: string[] }>) {
  const GO = process.env.PHPSHIP_API_URL ?? "http://127.0.0.1:8080";
  const { path } = await params;
  const url = new URL(req.url);
  const target = `${GO}/api/${path.join("/")}${url.search}`;
  const headers = new Headers();
  for (const h of PASS_HEADERS) {
    const v = req.headers.get(h);
    if (v) headers.set(h, v);
  }
  const init: RequestInit = { method: req.method, headers };
  if (req.method !== "GET" && req.method !== "HEAD") {
    init.body = await req.arrayBuffer();
  }
  let upstream: Response;
  try {
    upstream = await fetch(target, init);
  } catch (e) {
    return Response.json({ error: `API unreachable at ${GO}` }, { status: 502 });
  }
  const out = new Headers();
  const ct = upstream.headers.get("content-type");
  if (ct) out.set("content-type", ct);
  const setCookie = upstream.headers.get("set-cookie");
  if (setCookie) out.set("set-cookie", setCookie);
  return new Response(await upstream.arrayBuffer(), { status: upstream.status, headers: out });
}

export function GET(req: Request, ctx: { params: Promise<{ path: string[] }> }) {
  return proxy(req, ctx.params);
}
export function POST(req: Request, ctx: { params: Promise<{ path: string[] }> }) {
  return proxy(req, ctx.params);
}
export function PUT(req: Request, ctx: { params: Promise<{ path: string[] }> }) {
  return proxy(req, ctx.params);
}
export function DELETE(req: Request, ctx: { params: Promise<{ path: string[] }> }) {
  return proxy(req, ctx.params);
}
export function PATCH(req: Request, ctx: { params: Promise<{ path: string[] }> }) {
  return proxy(req, ctx.params);
}
