// Mock SSO gateway for `make demo-ui-auth-proxy`. It stands in for
// oauth2-proxy + Dex: it owns a fake SSO session, serves the JWKS, and forwards
// every request to the UI with a freshly minted `Authorization: Bearer` JWT.
// Demo only. There is no real authentication here.
import { createRequire } from "node:module";
import { pathToFileURL, fileURLToPath } from "node:url";
import http from "node:http";
import net from "node:net";
import path from "node:path";
import crypto from "node:crypto";

// jose is installed under ui/, not next to this file.
const uiDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../../../ui");
const josePath = createRequire(path.join(uiDir, "package.json")).resolve("jose");
const { SignJWT, generateKeyPair, exportJWK } = await import(pathToFileURL(josePath).href);

const PORT = Number(process.env.GATEWAY_PORT || 3000);
const UI_URL = new URL(process.env.UI_URL || "http://localhost:3001");
const PREFIX = (process.env.PREFIX || "").replace(/\/+$/, "");
const ISSUER = `http://localhost:${PORT}/_demo`;
const AUDIENCE = "hibernator-demo";
const COOKIE = "demo_sso";
const TOKEN_TTL = "5m";
const OLD_KEY_GRACE_MS = 60_000;

const USERS = {
  "demo-admin": ["hibernator-admins"],
  alice: ["team-a"],
  bob: ["on-call"],
  carol: ["viewers"],
  auditor: ["auditors"],
};

// Headers a client could use to spoof an identity, plus the ones we set ourselves.
const STRIPPED = ["authorization", "x-forwarded-prefix", "x-forwarded-host", "x-forwarded-proto"];
const STRIPPED_PREFIXES = ["x-auth-request-", "x-hibernator-"];

const log = (msg) => console.log(`[gateway] ${msg}`);

// keys: oldest first, the last one signs. retireAt is set on rotated-out keys.
const keys = [];
async function addKey() {
  const { publicKey, privateKey } = await generateKeyPair("RS256", { extractable: true });
  const kid = crypto.randomBytes(4).toString("hex");
  const jwk = { ...(await exportJWK(publicKey)), kid, alg: "RS256", use: "sig" };
  keys.push({ kid, jwk, privateKey, retireAt: null });
  return kid;
}
function liveKeys() {
  const now = Date.now();
  for (let i = keys.length - 2; i >= 0; i--) {
    if (keys[i].retireAt !== null && keys[i].retireAt <= now) keys.splice(i, 1);
  }
  return keys;
}
await addKey();

const sessions = new Map(); // session id -> user name
let jwksDownUntil = 0;

function mintToken(user) {
  const signer = keys[keys.length - 1];
  return new SignJWT({
    preferred_username: user,
    email: `${user}@example.com`,
    groups: USERS[user],
  })
    .setProtectedHeader({ alg: "RS256", kid: signer.kid })
    .setIssuer(ISSUER)
    .setAudience(AUDIENCE)
    .setSubject(`demo|${user}`)
    .setIssuedAt()
    .setExpirationTime(TOKEN_TTL)
    .sign(signer.privateKey);
}

function cookieValue(req, name) {
  for (const part of (req.headers.cookie || "").split(";")) {
    const [k, ...v] = part.trim().split("=");
    if (k === name) return v.join("=");
  }
  return "";
}

function sessionUser(req) {
  return sessions.get(cookieValue(req, COOKIE));
}

function send(res, status, body, headers = {}) {
  res.writeHead(status, { "content-type": "text/plain; charset=utf-8", ...headers });
  res.end(body);
}

function redirect(res, location, headers = {}) {
  res.writeHead(302, { location, ...headers });
  res.end();
}

function loginPage() {
  const buttons = Object.entries(USERS)
    .map(
      ([u, g]) =>
        `<a class="user" href="${PREFIX}/_demo/login?user=${u}"><b>${u}</b><span>groups: ${g.join(", ")}</span></a>`,
    )
    .join("");
  return `<!doctype html>
<html><head><meta charset="utf-8"><title>Demo SSO</title>
<style>
body{font:15px system-ui,sans-serif;max-width:420px;margin:12vh auto;padding:0 16px;color:#222}
h1{font-size:20px;margin:0 0 4px}p{color:#555;margin:0 0 20px}
.user{display:flex;justify-content:space-between;padding:12px 14px;margin:8px 0;border:1px solid #ccc;border-radius:6px;color:inherit;text-decoration:none}
.user:hover{background:#f3f3f3}.user span{color:#666}
small{display:block;margin-top:24px;color:#777}small a{color:#555}
</style></head><body>
<h1>Demo single sign-on</h1>
<p>Mock identity provider for the Hibernator auth proxy demo.</p>
${buttons}
<small>Demo controls:
<a href="${PREFIX}/_demo/rotate-key">rotate-key</a> ·
<a href="${PREFIX}/_demo/expire">expire</a> ·
<a href="${PREFIX}/_demo/jwks-down?seconds=30">jwks-down</a> ·
<a href="${PREFIX}/_demo/sign_out">sign_out</a></small>
</body></html>`;
}

// pathname is relative to /_demo (prefix already removed).
async function handleDemo(req, res, url, sub) {
  switch (sub) {
    case "/keys": {
      if (Date.now() < jwksDownUntil) {
        log("GET /_demo/keys -> 503 (jwks-down)");
        return send(res, 503, "jwks down for the demo");
      }
      const body = JSON.stringify({ keys: liveKeys().map((k) => k.jwk) });
      return send(res, 200, body, { "content-type": "application/json" });
    }
    case "/login": {
      const user = url.searchParams.get("user");
      if (!user) return send(res, 200, loginPage(), { "content-type": "text/html; charset=utf-8" });
      if (!USERS[user]) return send(res, 400, "unknown demo user");
      const sid = crypto.randomBytes(16).toString("hex");
      sessions.set(sid, user);
      log(`login ${user}`);
      return redirect(res, `${PREFIX}/`, {
        "set-cookie": `${COOKIE}=${sid}; Path=/; HttpOnly; SameSite=Lax`,
      });
    }
    case "/sign_out": {
      sessions.delete(cookieValue(req, COOKIE));
      log("sign_out");
      return redirect(res, `${PREFIX}/_demo/login`, {
        "set-cookie": `${COOKIE}=; Path=/; HttpOnly; Max-Age=0`,
      });
    }
    case "/rotate-key": {
      const prev = keys[keys.length - 1];
      prev.retireAt = Date.now() + OLD_KEY_GRACE_MS;
      const kid = await addKey();
      log(`rotate-key: ${prev.kid} -> ${kid} (old key stays in the JWKS for 60s)`);
      return send(res, 200, `signing key is now ${kid}; ${prev.kid} stays in the JWKS for 60s\n`);
    }
    case "/expire": {
      const had = sessions.delete(cookieValue(req, COOKIE));
      log(`expire (session ${had ? "dropped" : "not found"})`);
      return send(res, 200, "session expired; the next request is treated as unauthenticated\n");
    }
    case "/jwks-down": {
      const seconds = Math.max(1, Number(url.searchParams.get("seconds")) || 30);
      jwksDownUntil = Date.now() + seconds * 1000;
      log(`jwks-down for ${seconds}s`);
      return send(res, 200, `/_demo/keys answers 503 for ${seconds}s\n`);
    }
    default:
      return send(res, 404, "not found");
  }
}

function upstreamHeaders(req, upstreamPath, token) {
  const headers = { ...req.headers };
  for (const name of Object.keys(headers)) {
    if (STRIPPED.includes(name) || STRIPPED_PREFIXES.some((p) => name.startsWith(p))) delete headers[name];
  }
  if (headers.cookie) {
    const rest = headers.cookie
      .split(";")
      .map((c) => c.trim())
      .filter((c) => c && !c.startsWith(`${COOKIE}=`))
      .join("; ");
    if (rest) headers.cookie = rest;
    else delete headers.cookie;
  }
  if (token) headers.authorization = `Bearer ${token}`;
  headers["x-forwarded-host"] = req.headers.host || `localhost:${PORT}`;
  headers["x-forwarded-proto"] = "http";
  if (token && PREFIX && upstreamPath.stripped) headers["x-forwarded-prefix"] = PREFIX;
  return headers;
}

function proxy(req, res, upstreamPath, token) {
  const headers = upstreamHeaders(req, upstreamPath, token);
  const upstream = http.request(
    {
      hostname: UI_URL.hostname,
      port: UI_URL.port || 80,
      method: req.method,
      path: upstreamPath.path,
      headers,
    },
    (upRes) => {
      log(`${req.method} ${req.url} -> ${upstreamPath.path} ${upRes.statusCode}`);
      res.writeHead(upRes.statusCode, upRes.headers);
      res.flushHeaders(); // let SSE clients see the response before the first event
      upRes.pipe(res);
    },
  );
  upstream.on("error", (err) => {
    log(`${req.method} ${req.url} -> upstream error: ${err.message}`);
    if (!res.headersSent) send(res, 502, `UI not reachable at ${UI_URL.origin}: ${err.message}\n`);
    else res.destroy();
  });
  res.on("close", () => upstream.destroy());
  req.pipe(upstream);
}

function unauthenticated(req, res) {
  if ((req.headers.accept || "").includes("application/json")) {
    log(`${req.method} ${req.url} -> 401 (no session)`);
    return send(res, 401, JSON.stringify({ error: "unauthenticated" }), {
      "content-type": "application/json",
    });
  }
  log(`${req.method} ${req.url} -> 302 login (no session)`);
  return redirect(res, `${PREFIX}/_demo/login`);
}

const server = http.createServer(async (req, res) => {
  try {
    const url = new URL(req.url, `http://localhost:${PORT}`);
    const p = url.pathname;
    const withPrefix = (base) => PREFIX && (p === base || p.startsWith(`${base}/`));

    // /_demo is reachable at the root (issuer, JWKS) and under the prefix.
    for (const base of PREFIX ? [`${PREFIX}/_demo`, "/_demo"] : ["/_demo"]) {
      if (p === base || p.startsWith(`${base}/`)) {
        log(`demo ${req.method} ${p}${url.search}`);
        return await handleDemo(req, res, url, p.slice(base.length));
      }
    }

    // Static assets are not behind the SSO session, as in the docs' two-route setup.
    if (PREFIX && (p === "/_hibernator" || p.startsWith("/_hibernator/"))) {
      return proxy(req, res, { path: req.url, stripped: false }, null);
    }

    let upstreamPath = { path: req.url, stripped: false };
    if (PREFIX) {
      if (!withPrefix(PREFIX)) return send(res, 404, "not found (outside the demo prefix)\n");
      upstreamPath = { path: req.url.slice(PREFIX.length) || "/", stripped: true };
      if (!upstreamPath.path.startsWith("/")) upstreamPath.path = `/${upstreamPath.path}`;
    }

    const user = sessionUser(req);
    if (!user) return unauthenticated(req, res);
    proxy(req, res, upstreamPath, await mintToken(user));
  } catch (err) {
    log(`error: ${err.stack || err}`);
    if (!res.headersSent) send(res, 500, "gateway error\n");
    else res.destroy();
  }
});

// WebSocket upgrades (the dev server's hot reload) need a raw tunnel. Without one the upgrade
// request hangs, and a few of those use up the browser's connections to this origin.
server.on("upgrade", async (req, socket, head) => {
  const reject = (status, text) => socket.end(`HTTP/1.1 ${status} ${text}\r\nConnection: close\r\n\r\n`);
  try {
    const p = new URL(req.url, `http://localhost:${PORT}`).pathname;
    let upstreamPath = { path: req.url, stripped: false };
    let token = null;
    const isAsset = PREFIX && (p === "/_hibernator" || p.startsWith("/_hibernator/"));
    if (!isAsset) {
      if (PREFIX) {
        if (!(p === PREFIX || p.startsWith(`${PREFIX}/`))) return reject(404, "Not Found");
        upstreamPath = { path: req.url.slice(PREFIX.length) || "/", stripped: true };
        if (!upstreamPath.path.startsWith("/")) upstreamPath.path = `/${upstreamPath.path}`;
      }
      const user = sessionUser(req);
      if (!user) return reject(401, "Unauthorized");
      token = await mintToken(user);
    }
    const headers = upstreamHeaders(req, upstreamPath, token);
    const upstream = net.connect(Number(UI_URL.port || 80), UI_URL.hostname, () => {
      const lines = Object.entries(headers).map(([k, v]) => `${k}: ${v}`);
      upstream.write(`${req.method} ${upstreamPath.path} HTTP/1.1\r\n${lines.join("\r\n")}\r\n\r\n`);
      if (head?.length) upstream.write(head);
      socket.pipe(upstream);
      upstream.pipe(socket);
    });
    upstream.on("error", () => socket.destroy());
    socket.on("error", () => upstream.destroy());
    socket.on("close", () => upstream.destroy());
    log(`UPGRADE ${req.url} -> ${upstreamPath.path}`);
  } catch (err) {
    log(`upgrade error: ${err.stack || err}`);
    socket.destroy();
  }
});

server.listen(PORT, () => {
  log(`listening on http://localhost:${PORT}${PREFIX || ""}/ -> ${UI_URL.origin}`);
  log(`issuer ${ISSUER}  audience ${AUDIENCE}  jwks http://localhost:${PORT}/_demo/keys`);
});

for (const sig of ["SIGINT", "SIGTERM"]) {
  process.on(sig, () => {
    log(`${sig}, shutting down`);
    server.closeAllConnections();
    server.close(() => process.exit(0));
    setTimeout(() => process.exit(0), 1000).unref();
  });
}
