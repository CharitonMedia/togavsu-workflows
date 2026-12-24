'use strict';
// One check in a real browser: the links a staff page draws to a core page, in a frame
// with the core's exact sandbox list, open that page when a person clicks them. The
// frame can't move the window it sits in (the list has no allow-top-navigation), so a
// link with target="_top" does nothing; the link has to open a new tab. Everything is
// local and synthetic: a server in this process stands in for the core and the module.
const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const http = require('node:http');
const {spawn} = require('node:child_process');

// staffFrameSandbox in the core's internal/modules/http.go. It has no allow-same-origin
// and no allow-top-navigation.
const coreSandbox = 'allow-scripts allow-forms allow-downloads allow-popups allow-popups-to-escape-sandbox';
// The policy the module's own pages are served with (render in web.go).
const pagePolicy = "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'";
const framePath = '/m/workflows/matter';
const corePage = '/modules/workflows/matter';

// The links under test, cut from the page templates as they are written, with the
// template's values filled in. A link that is missing from its template fails the check.
function links() {
  const page = fs.readFileSync('pages/matter.html', 'utf8');
  const found = page.match(/<a href="\/files\/\{\{\$st\.FileID\}\}"[^>]*>Open document<\/a>/g) || [];
  assert.equal(found.length, 1, 'pages/matter.html draws one Open document link');
  return [{name: 'Open document on the matter Workflow tab', html: found[0].replace('{{$st.FileID}}', 'synthetic-file'), opens: '/files/synthetic-file'}];
}

function browserPath() {
  for (const named of [process.env.CHROME_BIN, process.env.CHROME_PATH]) {
    if (named && fs.existsSync(named)) return named;
  }
  for (const dir of (process.env.PATH || '').split(path.delimiter)) {
    for (const name of ['google-chrome', 'google-chrome-stable', 'chromium', 'chromium-browser']) {
      const candidate = path.join(dir, name);
      if (dir && fs.existsSync(candidate)) return candidate;
    }
  }
  throw new Error('No Chrome or Chromium was found. Set CHROME_BIN to one.');
}

// The DevTools protocol over the browser's own pipe: JSON messages ended by a zero byte.
class Browser {
  constructor(child) {
    this.child = child;
    this.next = 1;
    this.pending = new Map();
    this.events = [];
    let buffered = '';
    child.stdio[4].setEncoding('utf8');
    child.stdio[4].on('data', chunk => {
      buffered += chunk;
      for (let end = buffered.indexOf('\0'); end >= 0; end = buffered.indexOf('\0')) {
        const message = JSON.parse(buffered.slice(0, end));
        buffered = buffered.slice(end + 1);
        if (message.id) {
          const waiting = this.pending.get(message.id);
          this.pending.delete(message.id);
          if (message.error) waiting.reject(new Error(waiting.method + ': ' + message.error.message));
          else waiting.resolve(message.result);
        } else {
          this.events.push(message);
          if (this.onEvent) this.onEvent(message);
        }
      }
    });
  }
  send(method, params = {}, sessionId) {
    const id = this.next++;
    const message = {id, method, params};
    if (sessionId) message.sessionId = sessionId;
    this.child.stdio[3].write(JSON.stringify(message) + '\0');
    return new Promise((resolve, reject) => this.pending.set(id, {resolve, reject, method}));
  }
}

const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
// Waits for check to give a value. While it gives none, again runs about once a
// second: a click sent before the browser has drawn the frame reaches nothing, so
// the click is repeated until it lands. On a timeout, state says what the page held.
async function until(what, check, {again, state} = {}) {
  for (let waited = 0; waited < 30000; waited += 50) {
    const value = await check();
    if (value !== undefined && value !== false && value !== null) return value;
    if (again && waited > 0 && waited % 1000 === 0) await again();
    await pause(50);
  }
  throw new Error('Timed out waiting for ' + what + (state ? '. ' + await state() : ''));
}

for (const link of links()) {
  test('in the core\'s sandboxed frame, clicking ' + link.name + ' opens the page in a new tab', async t => {
    const server = http.createServer((req, res) => {
      const url = new URL(req.url, 'http://127.0.0.1');
      if (req.method === 'GET' && url.pathname === corePage) {
        res.writeHead(200, {'Content-Type': 'text/html; charset=utf-8'});
        res.end('<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Synthetic core page</title></head><body style="margin:0">' +
          '<iframe title="Workflows" src="' + framePath + '" sandbox="' + coreSandbox + '" referrerpolicy="no-referrer" style="border:0;display:block;width:800px;height:600px"></iframe></body></html>');
      } else if (req.method === 'GET' && url.pathname === framePath) {
        res.writeHead(200, {'Content-Type': 'text/html; charset=utf-8', 'Content-Security-Policy': pagePolicy});
        res.end('<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Workflows</title></head><body><main><p id="cell">' + link.html + '</p></main></body></html>');
      } else if (req.method === 'GET' && url.pathname === link.opens) {
        res.writeHead(200, {'Content-Type': 'text/html; charset=utf-8'});
        res.end('<!doctype html><html lang="en"><head><meta charset="utf-8"><title>Synthetic core record</title></head><body><h1>Synthetic core record</h1></body></html>');
      } else {
        res.writeHead(404);
        res.end();
      }
    });
    await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
    t.after(() => server.close());
    const origin = 'http://127.0.0.1:' + server.address().port;

    const profile = fs.mkdtempSync(path.join(os.tmpdir(), 'frame-link-'));
    const args = ['--headless=new', '--remote-debugging-pipe', '--no-first-run', '--no-default-browser-check', '--disable-gpu', '--user-data-dir=' + profile];
    // Chrome's own process sandbox needs kernel features a CI runner withholds. This is
    // not the frame's sandbox attribute, which is what the check is about.
    if (process.platform === 'linux') args.push('--no-sandbox');
    const child = spawn(browserPath(), [...args, 'about:blank'], {stdio: ['ignore', 'ignore', 'ignore', 'pipe', 'pipe']});
    const browser = new Browser(child);
    t.after(async () => {
      await Promise.race([browser.send('Browser.close').catch(() => {}), pause(3000)]);
      child.kill();
      await pause(200);
      fs.rmSync(profile, {recursive: true, force: true, maxRetries: 5, retryDelay: 200});
    });

    // Every script world the page and its frames make, wherever the browser runs them.
    const worlds = [];
    browser.onEvent = event => {
      if (event.method === 'Runtime.executionContextCreated') worlds.push({sessionId: event.sessionId, id: event.params.context.id});
      if (event.method === 'Target.attachedToTarget') {
        const session = event.params.sessionId;
        browser.send('Runtime.enable', {}, session).catch(() => {});
        browser.send('Target.setAutoAttach', {autoAttach: true, waitForDebuggerOnStart: false, flatten: true}, session).catch(() => {});
      }
    };
    // Runs an expression in the module's frame and returns its value, or undefined
    // while the frame isn't there.
    const inFrame = async expression => {
      for (const world of [...worlds].reverse()) {
        try {
          const reply = await browser.send('Runtime.evaluate', {contextId: world.id, returnByValue: true,
            expression: 'location.pathname === ' + JSON.stringify(framePath) + ' ? (' + expression + ') : undefined'}, world.sessionId);
          if (!reply.exceptionDetails && reply.result.value !== undefined) return reply.result.value;
        } catch { /* a world that has gone away */ }
      }
      return undefined;
    };
    const click = async (session, point) => {
      for (const type of ['mousePressed', 'mouseReleased']) {
        await browser.send('Input.dispatchMouseEvent', {type, x: point.x, y: point.y, button: 'left', clickCount: 1}, session);
      }
    };
    const pages = () => {
      const seen = new Map();
      for (const event of browser.events) {
        if ((event.method === 'Target.targetCreated' || event.method === 'Target.targetInfoChanged') && event.params.targetInfo.type === 'page') {
          seen.set(event.params.targetInfo.targetId, event.params.targetInfo.url);
        }
        if (event.method === 'Target.targetDestroyed') seen.delete(event.params.targetId);
      }
      return seen;
    };

    await browser.send('Target.setDiscoverTargets', {discover: true});
    const {targetId} = await browser.send('Target.createTarget', {url: 'about:blank'});
    const {sessionId} = await browser.send('Target.attachToTarget', {targetId, flatten: true});
    await browser.send('Emulation.setDeviceMetricsOverride', {width: 1000, height: 800, deviceScaleFactor: 1, mobile: false}, sessionId);
    await browser.send('Page.enable', {}, sessionId);
    await browser.send('Runtime.enable', {}, sessionId);
    await browser.send('Target.setAutoAttach', {autoAttach: true, waitForDebuggerOnStart: false, flatten: true}, sessionId);
    await browser.send('Page.navigate', {url: origin + corePage}, sessionId);

    // The frame sits at the page's top left corner, so a point in it is a point on the page.
    const centre = '(() => { const el = document.querySelector("#cell a"); if (!el || document.readyState !== "complete") return undefined;' +
      ' const r = el.getBoundingClientRect(); return JSON.stringify({x: r.left + r.width / 2, y: r.top + r.height / 2, origin: window.origin}); })()';
    const state = async () => {
      const version = await browser.send('Browser.getVersion').catch(() => ({}));
      return 'Browser ' + version.product + '. The link: ' + link.html + '. Pages: ' + JSON.stringify([...pages()]);
    };
    const at = JSON.parse(await until('the link in the frame', () => inFrame(centre), {state}));
    assert.equal(at.origin, 'null', 'the frame must run without allow-same-origin, as the core frames it');
    const before = pages().size;

    await click(sessionId, at);
    await until('a new tab at ' + link.opens, () => [...pages()].some(([id, url]) => id !== targetId && url === origin + link.opens),
      {state, again: () => pages().size === before ? click(sessionId, at) : undefined});
    assert.equal(pages().get(targetId), origin + corePage, 'the core page stays where it was');
    assert.ok(await inFrame('document.querySelector("#cell a") !== null'), 'the module frame stays where it was');
  });
}
