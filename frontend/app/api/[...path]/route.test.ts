import { afterEach, describe, expect, it, vi } from "vitest";

import { DELETE, GET, POST, PUT } from "./route";

afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

describe("same-origin API proxy", () => {
  it("forwards RPC paths, queries, methods, bodies, and protocol headers", async () => {
    vi.stubEnv("BACKEND_URL", "http://backend:8080");
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(
      new Response('{"ok":true}', {
        headers: { "content-type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const request = new Request("http://frontend/api/lemmyscheduler.v1.Posts/List?limit=5", {
      method: "POST",
      headers: {
        "content-type": "application/json",
        "connect-protocol-version": "1",
        "connect-timeout-ms": "5000",
        cookie: "not-forwarded",
        origin: "http://untrusted.example",
      },
      body: '{"pageSize":5}',
    });
    const response = await POST(request);

    expect(response.status).toBe(200);
    expect(await response.text()).toBe('{"ok":true}');
    expect(fetchMock).toHaveBeenCalledOnce();
    const [target, init] = fetchMock.mock.calls[0]!;
    expect(target).toBeInstanceOf(URL);
    expect(target.toString()).toBe("http://backend:8080/lemmyscheduler.v1.Posts/List?limit=5");
    expect(init?.method).toBe("POST");
    expect(new Headers(init?.headers).get("connect-protocol-version")).toBe("1");
    expect(new Headers(init?.headers).get("cookie")).toBeNull();
    expect(new Headers(init?.headers).get("origin")).toBeNull();
    expect(init?.body).toBeInstanceOf(ReadableStream);
    expect(init?.redirect).toBe("manual");
  });

  it("forwards image reads, uploads, mutations, and conditional response headers", async () => {
    vi.stubEnv("BACKEND_URL", "http://backend:8080");
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(
      new Response(null, {
        status: 304,
        headers: {
          etag: '"image-hash"',
          "cache-control": "private, max-age=0, must-revalidate",
        },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const getResponse = await GET(
      new Request("http://frontend/api/scheduled-posts/9/images/12?v=12", {
        headers: { "if-none-match": '"image-hash"' },
      }),
    );
    expect(getResponse.status).toBe(304);
    expect(getResponse.headers.get("etag")).toBe('"image-hash"');
    expect(getResponse.headers.get("cache-control")).toBe("private, max-age=0, must-revalidate");
    expect(new Headers(fetchMock.mock.calls[0]?.[1]?.headers).get("if-none-match")).toBe('"image-hash"');

    fetchMock.mockResolvedValueOnce(
      new Response('{"id":"12"}', {
        status: 200,
        headers: { "content-type": "application/json", "content-length": "11" },
      }),
    );
    const uploadResponse = await PUT(
      new Request("http://frontend/api/scheduled-posts/9/title-image", {
        method: "PUT",
        headers: { "content-type": "image/png" },
        body: "image bytes",
      }),
    );
    expect(uploadResponse.status).toBe(200);
    const [, uploadInit] = fetchMock.mock.calls[1]!;
    expect(uploadInit?.method).toBe("PUT");
    expect(new Headers(uploadInit?.headers).get("content-type")).toBe("image/png");
    expect(uploadInit?.body).toBeInstanceOf(ReadableStream);
    expect(await new Response(uploadInit?.body).text()).toBe("image bytes");
    expect(uploadResponse.headers.get("content-length")).toBeNull();

    fetchMock.mockResolvedValueOnce(
      new Response('{"id":"13"}', {
        status: 201,
        headers: { "content-type": "application/json" },
      }),
    );
    const bodyImageResponse = await POST(
      new Request("http://frontend/api/scheduled-posts/9/images", {
        method: "POST",
        headers: { "content-type": "image/png" },
        body: "body image bytes",
      }),
    );
    expect(bodyImageResponse.status).toBe(201);
    expect(fetchMock.mock.calls[2]?.[1]?.method).toBe("POST");

    fetchMock.mockResolvedValueOnce(new Response(null, { status: 204 }));
    const deleteResponse = await DELETE(
      new Request("http://frontend/api/scheduled-posts/9/images/12", { method: "DELETE" }),
    );
    expect(deleteResponse.status).toBe(204);
    expect(fetchMock.mock.calls[3]?.[1]?.method).toBe("DELETE");
  });

  it("preserves backend error statuses and bodies", async () => {
    vi.stubEnv("BACKEND_URL", "http://backend:8080");
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(
      new Response("post is not editable", {
        status: 409,
        headers: { "content-type": "text/plain" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const response = await DELETE(new Request("http://frontend/api/scheduled-posts/9/images/12", { method: "DELETE" }));

    expect(response.status).toBe(409);
    expect(await response.text()).toBe("post is not editable");
  });

  it("fails explicitly when the backend origin is missing or unsafe", async () => {
    const fetchMock = vi.fn<typeof fetch>();
    vi.stubGlobal("fetch", fetchMock);
    vi.spyOn(console, "error").mockImplementation(() => {});

    vi.stubEnv("BACKEND_URL", "");
    const missing = await GET(new Request("http://frontend/api/healthz"));
    expect(missing.status).toBe(500);

    vi.stubEnv("BACKEND_URL", "http://user:secret@backend:8080");
    const unsafe = await GET(new Request("http://frontend/api/healthz"));
    expect(unsafe.status).toBe(500);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("keeps the configured backend origin for paths beginning with double slashes", async () => {
    vi.stubEnv("BACKEND_URL", "http://backend:8080");
    const fetchMock = vi.fn<typeof fetch>().mockResolvedValue(new Response("ok"));
    vi.stubGlobal("fetch", fetchMock);

    await GET(new Request("http://frontend/api//other-host/healthz"));

    const [target] = fetchMock.mock.calls[0]!;
    expect(target).toBeInstanceOf(URL);
    expect(target.toString()).toBe("http://backend:8080//other-host/healthz");
  });
});
