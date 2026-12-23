export const dynamic = "force-dynamic";

const requestHeaderNames = [
  "accept",
  "cache-control",
  "connect-accept-encoding",
  "connect-protocol-version",
  "connect-timeout-ms",
  "content-type",
  "if-modified-since",
  "if-none-match",
  "pragma",
];

const hopByHopHeaders = [
  "connection",
  "keep-alive",
  "proxy-authenticate",
  "proxy-authorization",
  "te",
  "trailer",
  "transfer-encoding",
  "upgrade",
];

function configuredBackend(): URL | undefined {
  const value = process.env.BACKEND_URL;
  if (!value) {
    console.error("BACKEND_URL is required for the API proxy");
    return undefined;
  }

  try {
    const url = new URL(value);
    if (
      (url.protocol !== "http:" && url.protocol !== "https:") ||
      url.username !== "" ||
      url.password !== "" ||
      url.pathname !== "/" ||
      url.search !== "" ||
      url.hash !== ""
    ) {
      throw new Error("BACKEND_URL must be an HTTP(S) origin without credentials or a path");
    }
    return url;
  } catch (error) {
    console.error(error instanceof Error ? error.message : "BACKEND_URL is invalid");
    return undefined;
  }
}

async function proxy(request: Request): Promise<Response> {
  const backend = configuredBackend();
  if (!backend) {
    return new Response("API proxy is not configured", { status: 500 });
  }

  const incoming = new URL(request.url);
  const path = incoming.pathname.replace(/^\/api(?=\/|$)/, "") || "/";
  const target = new URL(backend.origin);
  target.pathname = path;
  target.search = incoming.search;
  const headers = new Headers();
  for (const name of requestHeaderNames) {
    const value = request.headers.get(name);
    if (value !== null) {
      headers.set(name, value);
    }
  }

  const init: RequestInit & { duplex?: "half" } = {
    method: request.method,
    headers,
    redirect: "manual",
    signal: request.signal,
  };
  if (request.body !== null && request.method !== "GET" && request.method !== "HEAD") {
    init.body = request.body;
    init.duplex = "half";
  }

  try {
    const upstream = await fetch(target, init);
    const responseHeaders = new Headers(upstream.headers);
    for (const name of hopByHopHeaders) {
      responseHeaders.delete(name);
    }
    responseHeaders.delete("content-length");
    responseHeaders.delete("set-cookie");

    const body = upstream.status === 204 || upstream.status === 304 ? null : upstream.body;
    return new Response(body, {
      status: upstream.status,
      headers: responseHeaders,
    });
  } catch (error) {
    console.error("API proxy request failed:", error instanceof Error ? error.message : "unknown error");
    return new Response("Backend service unavailable", { status: 502 });
  }
}

export const GET = proxy;
export const POST = proxy;
export const PUT = proxy;
export const DELETE = proxy;
