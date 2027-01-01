// Preview harness for the MCP Apps plan progress card. NOT part of the build and
// never embedded: the twin of preview-mcp-board.mjs. It writes a stand-alone host
// page that loads the built card (web/build-mcp-app/plan-progress.html) in a
// sandboxed iframe and plays the host side with the SDK's own AppBridge and a
// canned server.
//
//   node scripts/build-mcp-app.mjs
//   node scripts/preview-mcp-plan-progress.mjs <out-dir>           # writes <out-dir>/plan-progress-preview.html
//   node scripts/preview-mcp-plan-progress.mjs <out-dir> --shots   # also screenshots the states
//
// Open plan-progress-preview.html?mode=inline&theme=dark&state=archived&vars=1 by hand to poke at it.
// Modes: fullscreen (default), inline. States: normal, statuses, truncated, error, slowed, unreadable, plan-blocker, archived, empty, missing.
import { build } from 'esbuild';
import path from 'node:path';
import fs from 'node:fs';
import { fileURLToPath, pathToFileURL } from 'node:url';

const web = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const [outArg, ...flags] = process.argv.slice(2);
if (!outArg || outArg.startsWith('--')) {
	console.error('usage: node scripts/preview-mcp-plan-progress.mjs <out-dir> [--shots]');
	process.exit(2);
}
const outDir = path.resolve(outArg);
const cardPath = path.join(web, 'build-mcp-app/plan-progress.html');
if (!fs.existsSync(cardPath) || fs.statSync(cardPath).size < 1024) {
	console.error('preview-mcp-plan-progress: build the card first (node scripts/build-mcp-app.mjs)');
	process.exit(1);
}

// Runs in the preview page. `CARD_HTML` is defined at bundle time.
const hostSource = String.raw`
import { AppBridge, PostMessageTransport } from '@modelcontextprotocol/ext-apps/app-bridge';

const params = new URLSearchParams(location.search);
const theme = params.get('theme') === 'dark' ? 'dark' : 'light';
const mode = params.get('mode') === 'inline' ? 'inline' : 'fullscreen';
const state = params.get('state') ?? 'normal';
document.documentElement.dataset.theme = theme;
document.documentElement.dataset.mode = mode;

// A deliberately un-Pad palette, to show the card takes the host's variables.
const hostVariables = theme === 'dark'
	? { '--color-background-primary': '#14202b', '--color-background-secondary': '#1d2e3d', '--color-text-primary': '#e6f0f7', '--color-text-secondary': '#93a9ba', '--color-border-primary': '#35506a', '--color-ring-primary': '#5cc8ff', '--font-sans': 'Georgia, serif', '--border-radius-md': '2px' }
	: { '--color-background-primary': '#fdf8ee', '--color-background-secondary': '#f1e7d0', '--color-text-primary': '#3a2c12', '--color-text-secondary': '#7d6a45', '--color-border-primary': '#d5c29a', '--color-ring-primary': '#b3590a', '--font-sans': 'Georgia, serif', '--border-radius-md': '2px' };

const blocker = (ref, status, terminal = false, in_plan = true) => ({ ref, title: 'Blocker ' + ref, status, terminal, in_plan });
const row = (n, wave, title, status, over = {}) => ({
	id: 'id-' + n, ref: 'TASK-' + n, title, status, terminal: status === 'done' || status === 'cancelled',
	abandoned: status === 'cancelled', assignee: '', wave, blockers: [], ...over
});
const full = {
	workspace: 'acme',
	plan: { ref: 'PLAN-12', title: 'Harden sign-in', status: 'active', terminal: false, archived: false },
	progress: { done: 2, total: 6 },
	counts: [
		{ status: 'open', terminal: false, abandoned: false, count: 2 },
		{ status: 'in-progress', terminal: false, abandoned: false, count: 2 },
		{ status: 'done', terminal: true, abandoned: false, count: 2 },
		{ status: 'cancelled', terminal: true, abandoned: true, count: 1 }
	],
	children: [
		row(108, 1, 'Add the sign-in audit log', 'done', { assignee: 'Grace Hopper' }),
		row(112, 1, 'Hash recovery codes at rest', 'done', { assignee: 'Ada Lovelace' }),
		row(97, 1, 'Carry the return path in a cookie', 'cancelled'),
		row(128, 2, 'Redirect back to the requested page after sign-in <img src=x onerror=alert(1)>', 'in-progress', { assignee: 'Ada Lovelace', blockers: [blocker('TASK-108', 'done', true)] }),
		row(126, 2, 'Passkey enrollment from the account menu, including the recovery path for a lost device', 'in-progress', { assignee: 'Linus Okafor', blockers: [blocker('TASK-108', 'done', true)] }),
		row(131, 3, 'Rate-limit the password reset endpoint per account', 'open', { blockers: [blocker('TASK-64', 'open', false, false), blocker('TASK-128', 'in-progress')] }),
		row(140, 4, 'Document the recovery-code flow', 'open', { blockers: [blocker('TASK-126', 'in-progress'), blocker('TASK-131', 'open')] })
	],
	references: [
		{ id: 'r1', ref: 'DOC-6', title: 'Sign-in threat model', status: 'published' },
		{ id: 'r2', ref: 'DOC-9', title: 'Session token format', status: 'draft' }
	],
	has_cycle: false, truncated: false
};
// Counts are listed as the tool returns them: in the collection's status order.
// "waiting" is a status pad has no color for. No title here is markup, so these
// shots can be shown as they are.
const count = (status, n, terminal = false) => ({ status, terminal, abandoned: false, count: n });
const statuses = {
	...full,
	progress: { done: 2, total: 10 },
	counts: [count('open', 2), count('in-progress', 2), count('review', 2), count('blocked', 1), count('waiting', 1), count('done', 2, true)],
	children: [
		row(108, 1, 'Add the sign-in audit log', 'done', { assignee: 'Grace Hopper' }),
		row(112, 1, 'Hash recovery codes at rest', 'done', { assignee: 'Ada Lovelace' }),
		row(126, 2, 'Passkey enrollment from the account menu', 'in-progress', { assignee: 'Linus Okafor', blockers: [blocker('TASK-108', 'done', true)] }),
		row(128, 2, 'Redirect back to the requested page after sign-in', 'in-progress', { assignee: 'Ada Lovelace', blockers: [blocker('TASK-108', 'done', true)] }),
		row(129, 2, 'Lock an account after repeated failed codes', 'review', { assignee: 'Grace Hopper', blockers: [blocker('TASK-108', 'done', true)] }),
		row(130, 2, 'Show active sessions in settings', 'review', { assignee: 'Linus Okafor', blockers: [blocker('TASK-108', 'done', true)] }),
		row(131, 3, 'Rate-limit the password reset endpoint per account', 'blocked', { blockers: [blocker('TASK-64', 'open', false, false), blocker('TASK-128', 'in-progress')] }),
		row(134, 3, 'Security review of the passkey flow', 'waiting', { blockers: [blocker('TASK-126', 'in-progress')] }),
		row(140, 4, 'Document the recovery-code flow', 'open', { blockers: [blocker('TASK-126', 'in-progress'), blocker('TASK-131', 'blocked')] }),
		row(141, 4, 'Email people when a new device signs in', 'open', { blockers: [blocker('TASK-131', 'blocked')] })
	]
};
const answers = {
	statuses,
	// As a cut list reads: TASK-64 has no row, so the card cannot say where it is.
	truncated: { ...statuses, truncated: true },
	'plan-blocker': { ...statuses, children: statuses.children.map(child => child.ref === 'TASK-134'
		? { ...child, blockers: [blocker('PLAN-12', 'active', false, false), ...child.blockers] } : child) },
	unreadable: { unexpected: true },
	archived: { ...full, plan: { ...full.plan, archived: true } },
	empty: { ...full, plan: { ...full.plan, title: 'Plan the next quarter', status: 'draft' }, progress: { done: 0, total: 0 }, counts: [], children: [], references: [] }
};

const ok = body => ({ structuredContent: body, content: [{ type: 'text', text: 'plan progress' }] });
const fail = (code, message) => {
	const body = { error: { code, message } };
	return { isError: true, structuredContent: body, content: [{ type: 'text', text: JSON.stringify(body) }] };
};
const first = state === 'missing' ? fail('item_not_found', 'Item not found') : ok(answers[state] ?? full);
const calls = [];
window.previewCalls = calls;

async function callTool({ name, arguments: args = {} }) {
	calls.push({ name, args });
	if (name !== 'pad_plan_progress') return fail('not_found', 'unknown tool');
	if (state === 'slowed') return fail('too_large', 'The answer is too large to return');
	if (state === 'error') return fail('server_error', 'pad plan progress: the server did not answer');
	return first;
}

const frame = document.querySelector('iframe');
const bridge = new AppBridge(null, { name: 'plan-progress-preview', version: '0' }, { serverTools: {} }, {
	hostContext: {
		theme, displayMode: mode, availableDisplayModes: ['inline', 'fullscreen'], locale: 'en-GB', timeZone: 'UTC', platform: 'web',
		...(params.get('vars') ? { styles: { variables: hostVariables } } : {})
	}
});
bridge.oncalltool = callTool;
bridge.onsizechange = ({ height }) => {
	if (mode !== 'inline' || typeof height !== 'number') return;
	frame.style.height = height + 'px';
};
bridge.oninitialized = async () => {
	await bridge.sendToolInput({ arguments: { action: 'show', workspace: 'acme', ref: 'PLAN-12' } });
	await bridge.sendToolResult(first);
	document.body.dataset.ready = '1';
};
// Listen before the card loads: it starts the handshake as soon as its script runs.
await bridge.connect(new PostMessageTransport(frame.contentWindow, frame.contentWindow));
frame.srcdoc = CARD_HTML;
`;

const bundled = await build({
	stdin: { contents: hostSource, resolveDir: web, loader: 'js' },
	bundle: true, format: 'esm', platform: 'browser', target: 'es2022', write: false, logLevel: 'warning',
	define: { CARD_HTML: JSON.stringify(fs.readFileSync(cardPath, 'utf8')) }
});
const hostScript = bundled.outputFiles[0].text.replace(/<\/script/gi, '<\\/script');

const page = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Pad plan progress preview</title>
<style>
	:root { color-scheme: light; --page: #faf9f5; --ink: #1f1e1c; --dim: #6f6d66; --line: #dedbd2; --bubble: #f0eee6; }
	:root[data-theme='dark'] { color-scheme: dark; --page: #1b1b19; --ink: #f2f0ea; --dim: #a5a299; --line: #45443f; --bubble: #2c2c2a; }
	body { margin: 0; background: var(--page); color: var(--ink); font: 15px/1.5 system-ui, sans-serif; }
	main { max-width: 760px; margin: 0 auto; padding: 20px 16px 28px; display: flex; flex-direction: column; gap: 14px; }
	.user { align-self: flex-end; max-width: 80%; padding: 8px 14px; border-radius: 14px; background: var(--bubble); }
	.tool { color: var(--dim); font-size: 13px; }
	/* What a host does for a view that asks for prefersBorder. */
	.frame { border: 1px solid var(--line); border-radius: 12px; overflow: hidden; }
	iframe { display: block; width: 100%; height: 0; border: 0; }
	p { margin: 0; }
	/* Fullscreen: the view owns the whole viewport and the conversation is gone. */
	:root[data-mode='fullscreen'] main > :not(.frame) { display: none; }
	:root[data-mode='fullscreen'] main { max-width: none; padding: 0; }
	:root[data-mode='fullscreen'] .frame { border: 0; border-radius: 0; }
	:root[data-mode='fullscreen'] iframe { height: 100vh; }
</style>
</head>
<body>
<main>
	<p class="user">How far along is the sign-in hardening plan?</p>
	<p class="tool">Pad &middot; pad_plan_progress</p>
	<div class="frame"><iframe title="Pad plan progress" sandbox="allow-scripts"></iframe></div>
	<p>Here is where the plan stands.</p>
</main>
<script type="module">${hostScript}</script>
</body>
</html>
`;
fs.mkdirSync(outDir, { recursive: true });
const previewPath = path.join(outDir, 'plan-progress-preview.html');
fs.writeFileSync(previewPath, page);
console.log(`preview-mcp-plan-progress: wrote ${previewPath}`);

if (flags.includes('--shots')) {
	const { chromium } = await import('@playwright/test');
	const browser = await chromium.launch();
	const failures = [];
	// [name, width, height, theme, mode, state, extra]
	const shots = [];
	for (const theme of ['light', 'dark']) {
		shots.push([`fullscreen-desktop-${theme}`, 1280, 800, theme, 'fullscreen', 'normal', '']);
		shots.push([`inline-desktop-${theme}`, 1280, 800, theme, 'inline', 'normal', '']);
		shots.push([`statuses-desktop-${theme}`, 1280, 800, theme, 'fullscreen', 'statuses', '']);
		shots.push([`statuses-host-${theme}`, 1280, 800, theme, 'fullscreen', 'statuses', 'vars']);
		shots.push([`truncated-desktop-${theme}`, 1280, 800, theme, 'fullscreen', 'truncated', '']);
		shots.push([`inline-phone-${theme}`, 390, 780, theme, 'inline', 'normal', '']);
		shots.push([`archived-desktop-${theme}`, 1280, 800, theme, 'fullscreen', 'archived', '']);
		shots.push([`error-desktop-${theme}`, 1280, 800, theme, 'inline', 'error', '']);
		for (const state of ['slowed', 'unreadable', 'plan-blocker']) {
			shots.push([`${state}-desktop-${theme}`, 1280, 800, theme, 'fullscreen', state, '']);
			shots.push([`${state}-phone-${theme}`, 390, 780, theme, 'fullscreen', state, '']);
		}
	}
	shots.push(['empty-desktop-light', 1280, 800, 'light', 'inline', 'empty', '']);
	shots.push(['not-found-desktop-light', 1280, 800, 'light', 'inline', 'missing', '']);
	shots.push(['inline-desktop-light-vars', 1280, 800, 'light', 'inline', 'normal', 'vars']);
	try {
		for (const [name, width, height, theme, mode, state, extra] of shots) {
			const context = await browser.newContext({ viewport: { width, height }, colorScheme: theme, hasTouch: width < 600, isMobile: width < 600 });
			const tab = await context.newPage();
			// The slowed state needs a poll to fail, and the first is due after a minute.
			if (state === 'slowed') await tab.clock.install();
			const errors = [];
			tab.on('pageerror', error => errors.push(String(error)));
			tab.on('console', message => { if (message.type() === 'error') errors.push(message.text()); });
			const url = new URL(pathToFileURL(previewPath));
			url.search = new URLSearchParams({ theme, mode, state, ...(extra ? { [extra]: '1' } : {}) }).toString();
			await tab.goto(url.href);
			await tab.waitForSelector('body[data-ready]');
			const card = tab.frameLocator('iframe');
			await card.locator('.plan').waitFor();
			if (state === 'error') {
				await card.getByRole('button', { name: 'Refresh' }).click();
				await card.getByRole('alert').waitFor();
			}
			if (state === 'slowed') {
				await tab.clock.runFor(61_000);
				await card.getByText(/retrying/).waitFor();
				// The ring the keyboard shows on the scrolling section.
				await tab.keyboard.press('Tab');
			}
			if (state === 'unreadable') await card.getByRole('alert').waitFor();
			await new Promise(done => setTimeout(done, 250));
			if (await card.locator('img').count() > 0) failures.push(`${name}: a title rendered an img element`);
			const overflow = await card.locator('html').evaluate(el => el.scrollWidth - el.clientWidth);
			if (overflow > 0) failures.push(`${name}: the view is ${overflow}px wider than its frame`);
			const sent = await tab.evaluate(() => window.previewCalls);
			for (const call of sent) if (`${call.name}:${call.args.action}` !== 'pad_plan_progress:show') failures.push(`${name}: unexpected call ${call.name}:${call.args.action}`);
			if (errors.length > 0) failures.push(`${name}: ${errors.join(' | ')}`);
			await tab.screenshot({ path: path.join(outDir, `${name}.png`), fullPage: mode === 'inline' });
			console.log(`preview-mcp-plan-progress: ${name}.png`);
			await context.close();
		}
	} finally {
		await browser.close();
	}
	if (failures.length > 0) {
		console.error('preview-mcp-plan-progress: FAILED\n  ' + failures.join('\n  '));
		process.exit(1);
	}
}
