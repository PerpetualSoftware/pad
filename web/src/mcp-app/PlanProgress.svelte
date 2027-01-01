<script lang="ts">
	// The pad_plan_progress view an MCP Apps host renders inline or fullscreen:
	// one plan's progress, its tasks by dependency wave and its reference items.
	// Everything reaches the server through the bridge passed in as `connect`;
	// item text is only ever rendered as escaped text, and nothing is written.
	import { onMount, untrack } from 'svelte';
	import type { Bridge, HostContext, connectApp } from './bridge';
	import { parseToolError, type ToolResultLike } from './model';
	import { nextDelay, shouldPoll } from './boardModel';
	import { barModel, groupWaves, openColor, parsePlanProgress, PLAN_POLL_MS, type PlanChild, type PlanProgress } from './planProgressModel';

	type ToolError = { code: string; message: string };
	/** `failed` leaves the card as it is, and the caller says why; `dropped` has nothing left to say. */
	type Reload = { outcome: 'ok' | 'dropped' } | { outcome: 'failed'; text: string };

	let { connect }: { connect: typeof connectApp } = $props();

	let data = $state.raw<PlanProgress | null>(null);
	/** Shown instead of the card when the plan could not be read, or can no longer be. */
	let failure = $state.raw<string | null>(null);
	/** Why the last refresh failed; the card keeps what it last read. */
	let notice = $state.raw<string | null>(null);
	let host = $state.raw<HostContext>({});
	let visible = $state(true);
	let refreshing = $state(false);
	let slowed = $state(false);
	let syncedAt = $state.raw<Date | null>(null);

	// Plain variables on purpose: nothing renders from them, and the polling
	// effect must not depend on what it writes.
	let args: Record<string, unknown> = {};
	/** The workspace and ref of the last good answer, for a host that sent no input. */
	let answered: { workspace: string; ref: string } | undefined;
	let generation = 0;
	let bridge: Promise<Bridge> | undefined;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let delay = 0;
	let dueAt = 0;
	let polling = false;
	let reloading: Promise<Reload> | undefined;
	let destroyed = false;
	/** The reason last dismissed; a poll that fails the same way again stays silent. */
	let dismissed: string | undefined;

	onMount(() => {
		const onVisibility = () => { visible = document.visibilityState === 'visible'; };
		onVisibility();
		document.addEventListener('visibilitychange', onVisibility);
		bridge = connect({
			onToolInput(next) { args = next; answered = undefined; reset(); },
			onToolResult(result) { showResult(result); },
			onHostContext(ctx) { host = { ...host, ...ctx }; }
		});
		// A host that never completes the handshake leaves an empty view, not an unhandled rejection.
		bridge.catch(() => {});
		return () => {
			destroyed = true;
			generation++;
			disarm();
			document.removeEventListener('visibilitychange', onVisibility);
		};
	});

	function stringArg(key: string): string | undefined {
		const value = args[key];
		return typeof value === 'string' && value !== '' ? value : undefined;
	}
	// The ref asked for, not plan.ref: the server may answer with the current ref
	// of a moved item or a slug, and a late answer is told apart by generation.
	const target = () => ({ workspace: answered?.workspace ?? stringArg('workspace'), ref: stringArg('ref') ?? (answered?.ref || undefined) });

	function reset() {
		generation++;
		disarm();
		data = null; failure = null; notice = null; refreshing = false; slowed = false; syncedAt = null;
		delay = 0; dueAt = 0; reloading = undefined; dismissed = undefined;
	}

	function showResult(result: ToolResultLike) {
		reset();
		const error = parseToolError(result);
		if (error) { failure = describe(error); return; }
		const parsed = parsePlanProgress(result.structuredContent);
		if (parsed) adopt(parsed);
		else failure = UNREADABLE;
	}

	// Codes: internal/mcp/errors.go. item_not_found is this tool's answer for a
	// hidden, missing or removed plan.
	const NOT_FOUND = ['item_not_found', 'not_found'];
	const GONE = [...NOT_FOUND, 'unknown_workspace', 'permission_denied', 'auth_required'];
	const describe = (error: ToolError): string => NOT_FOUND.includes(error.code) ? 'Plan not found' : error.message;
	const isRateLimit = (error: ToolError): boolean => error.code === 'rate_limited' || error.code === '429' || /\b429\b/.test(error.message);
	const UNREADABLE = 'The plan could not be read';
	/** The same, when the card still shows an earlier answer. */
	const unread = (): string => data === null ? UNREADABLE : 'The plan could not be reloaded';

	function adopt(next: PlanProgress) {
		data = next;
		answered = { workspace: next.workspace, ref: next.plan.ref };
		failure = null;
		notice = null;
		dismissed = undefined;
		slowed = false;
		syncedAt = new Date();
		// A fresh answer starts the usual pace over.
		delay = nextDelay(0, false, PLAN_POLL_MS);
		dueAt = Date.now() + delay;
		// Decided again on every answer: an archived plan is not polled.
		if (untrack(() => live)) arm();
		else disarm();
	}

	/** Re-runs show and replaces the card. One at a time; a second caller shares the first's answer. */
	function reload(): Promise<Reload> {
		if (reloading) return reloading;
		const started = runShow().finally(() => { if (reloading === started) reloading = undefined; });
		reloading = started;
		return started;
	}
	async function runShow(): Promise<Reload> {
		const { workspace, ref } = target();
		if (ref === undefined) return { outcome: 'dropped' };
		const mine = generation;
		let error: ToolError | undefined;
		try {
			if (!bridge) throw new Error('Not connected');
			const result = await (await bridge).call('pad_plan_progress', { action: 'show', ...(workspace === undefined ? {} : { workspace }), ref });
			if (mine !== generation) return { outcome: 'dropped' };
			error = parseToolError(result);
			const parsed = error ? null : parsePlanProgress(result.structuredContent);
			if (parsed) { adopt(parsed); return { outcome: 'ok' }; }
		} catch (caught) {
			if (mine !== generation) return { outcome: 'dropped' };
			return { outcome: 'failed', text: caught instanceof Error && caught.message ? caught.message : unread() };
		}
		if (!error) return { outcome: 'failed', text: unread() };
		if (isRateLimit(error)) return { outcome: 'failed', text: 'Too many requests; try again in a moment' };
		if (GONE.includes(error.code)) {
			// Nothing this viewer may keep seeing.
			disarm();
			data = null; notice = null;
			failure = describe(error);
			return { outcome: 'dropped' };
		}
		return { outcome: 'failed', text: error.message || unread() };
	}

	async function refresh() {
		if (refreshing) return;
		const mine = generation;
		refreshing = true;
		const result = await reload();
		if (mine !== generation) return;
		refreshing = false;
		if (result.outcome !== 'failed') return;
		// Asked for by hand, so the reason shows even if it was dismissed before.
		if (data === null) failure = result.text;
		else showNotice(result.text);
	}

	function showNotice(text: string) {
		notice = text;
		dismissed = undefined;
	}
	function dismissNotice() {
		dismissed = notice ?? undefined;
		notice = null;
	}

	// --- live updates -------------------------------------------------------

	// Nothing renders from the arguments and the last answer themselves, but each
	// change of them comes with a new card or a new failure.
	const canReload = $derived.by(() => { void data; void failure; return target().ref !== undefined; });
	const live = $derived(data !== null && !data.plan.archived && canReload && shouldPoll({ displayMode: host.displayMode, visible }));
	$effect(() => {
		const on = live;
		untrack(() => (on ? arm() : disarm()));
	});

	/** Waits out what is left of the current delay, so hiding and showing the view never polls early. */
	function arm() {
		if (destroyed || polling) return;
		disarm();
		timer = setTimeout(() => { timer = undefined; void poll(); }, Math.max(0, dueAt - Date.now()));
	}
	function disarm() {
		if (timer !== undefined) clearTimeout(timer);
		timer = undefined;
	}

	// No delta call exists for this card: a new `blocks` link does not move an
	// item's seq, so each poll is a full show.
	async function poll() {
		if (!data || polling) return;
		const mine = generation;
		polling = true;
		let result: Reload;
		try {
			result = await reload();
		} finally {
			polling = false;
		}
		// A newer tool result replaced this card while the call was out; its own
		// poll could not be armed until now.
		if (mine !== generation) {
			if (untrack(() => live)) arm();
			return;
		}
		const slow = result.outcome === 'failed';
		if (result.outcome === 'failed' && result.text !== dismissed) showNotice(result.text);
		// A successful show already set the pace in adopt.
		if (slow || dueAt <= Date.now()) {
			delay = nextDelay(delay, slow, PLAN_POLL_MS);
			dueAt = Date.now() + delay;
		}
		slowed = slow;
		if (untrack(() => live)) arm();
	}

	// --- what is drawn --------------------------------------------------------

	const bar = $derived(data ? barModel(data) : { segments: [], legend: [] });
	const waves = $derived(data ? groupWaves(data.children) : []);
	const fullscreen = $derived(host.displayMode === 'fullscreen');
	const insets = $derived(host.safeAreaInsets);
	const syncedLabel = $derived.by(() => {
		if (!syncedAt) return '';
		try {
			return new Intl.DateTimeFormat(host.locale, { timeStyle: 'short', timeZone: host.timeZone }).format(syncedAt);
		} catch {
			return syncedAt.toLocaleTimeString();
		}
	});
	const label = $derived(data ? data.plan.ref || data.plan.title || 'this plan' : '');

	/** Finished and abandoned blockers no longer block, and a closed task waits for
	 *  nothing. The plan itself can be a blocker. In a cut list, any other blocker with
	 *  no row may be a child that was cut, so it is not called outside the plan. */
	const blockedBy = (child: PlanChild): string => {
		if (child.terminal) return '';
		const elsewhere = data?.truncated ? 'not in the 300 listed' : 'outside this plan';
		return child.blockers
			.filter(blocker => !blocker.terminal)
			.map(blocker => blocker.in_plan ? blocker.ref : `${blocker.ref} (${blocker.ref === data?.plan.ref ? 'this plan' : elsewhere})`)
			.join(', ');
	};

	/** The row's status color, as in the bar; an abandoned row takes none. */
	const pillColor = (child: PlanChild): string | undefined => {
		if (child.abandoned) return undefined;
		return child.terminal ? 'var(--live)' : openColor(child.status);
	};
</script>

{#if data}
	<!-- Fullscreen this section scrolls, so the keyboard must be able to reach it. -->
	<!-- svelte-ignore a11y_no_noninteractive_tabindex -->
	<section
		class="plan" class:fullscreen aria-label="Progress of {label}" aria-busy={refreshing}
		tabindex={fullscreen ? 0 : undefined}
		style:--inset-top="{insets?.top ?? 0}px" style:--inset-right="{insets?.right ?? 0}px"
		style:--inset-bottom="{insets?.bottom ?? 0}px" style:--inset-left="{insets?.left ?? 0}px"
	>
		<header class="top">
			<div class="heading">
				<p class="eyebrow">
					<span>{data.workspace}</span>
					{#if data.plan.ref}<span class="ref">{data.plan.ref}</span>{/if}
					<span class="pill">{data.plan.status || 'no status'}</span>
					{#if data.plan.archived}<span class="pill archived">Archived</span>{/if}
				</p>
				<h2 class="title">{data.plan.title}</h2>
				{#if data.progress.total > 0}<p class="tally">{data.progress.done}/{data.progress.total} done</p>{/if}
			</div>
			<div class="sync">
				<!-- Always present so the live region exists before it speaks. -->
				<span class="sync-status" role="status">
					{#if refreshing}Refreshing…
					{:else if live}<span class="dot" class:slowed aria-hidden="true"></span>{slowed ? `As of ${syncedLabel}, retrying` : 'Live'}
					{:else if syncedLabel}As of {syncedLabel}{/if}
				</span>
				{#if !live && canReload}
					<button type="button" class="button" disabled={refreshing} onclick={refresh}>Refresh</button>
				{/if}
			</div>
		</header>

		{#if notice}
			<p class="notice error" role="alert">
				<span>{notice}</span>
				<button type="button" class="icon-button" aria-label="Dismiss notice" onclick={dismissNotice}>
					<svg viewBox="0 0 16 16" width="12" height="12" aria-hidden="true" focusable="false">
						<path d="M4 4l8 8M12 4l-8 8" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" />
					</svg>
				</button>
			</p>
		{/if}

		<div class="progress">
			{#if data.progress.total > 0}
				<div class="bar" aria-hidden="true">
					{#each bar.segments as segment (segment.key)}
						<span data-tone={segment.tone} style:flex-grow={segment.count} style:--swatch={segment.color}></span>
					{/each}
				</div>
			{:else}
				<p class="none">No work to count</p>
			{/if}
			{#if bar.legend.length > 0}
				<ul class="legend" role="list">
					{#each bar.legend as entry (entry.key)}
						<li data-tone={entry.tone} style:--swatch={entry.color}>
							<i aria-hidden="true"></i>{entry.label} <b>{entry.count}</b>
							{#if entry.tone === 'abandoned'}<span class="uncounted">not counted</span>{/if}
						</li>
					{/each}
				</ul>
			{/if}
		</div>

		{#if data.has_cycle}
			<p class="note">Some tasks block each other in a cycle; they and the tasks behind them share the last wave.</p>
		{/if}
		{#if data.truncated}
			<p class="note">Only 300 items under this plan are shown, open work first.</p>
		{/if}

		{#each waves as group (group.wave)}
			<section class="group" aria-label="Wave {group.wave}">
				<h3 class="group-head">Wave {group.wave}</h3>
				<ul class="rows" role="list">
					{#each group.children as child (child.id)}
						{@const blockers = blockedBy(child)}
						<li class="row" class:done={child.terminal && !child.abandoned} class:abandoned={child.abandoned}>
							<span class="state" class:tinted={!child.abandoned} style:--pill={pillColor(child)}>{child.status || 'no status'}</span>
							<span class="ref">{child.ref}</span>
							<span class="main">
								<span class="item-title">{child.title}</span>
								{#if child.abandoned}<span class="sub">closed without delivering</span>{/if}
								{#if blockers}<span class="sub blocked">Blocked by {blockers}</span>{/if}
							</span>
							<span class="who">{child.assignee}</span>
						</li>
					{/each}
				</ul>
			</section>
		{/each}

		{#if data.references.length > 0}
			<section class="group" aria-label="References">
				<h3 class="group-head">References ({data.references.length})</h3>
				<ul class="rows" role="list">
					{#each data.references as reference (reference.id)}
						<li class="row">
							<span class="state">{reference.status || 'no status'}</span>
							<span class="ref">{reference.ref}</span>
							<span class="main"><span class="item-title">{reference.title}</span></span>
						</li>
					{/each}
				</ul>
			</section>
		{/if}
	</section>
{:else if failure}
	<div class="plan failed">
		<p class="notice error" role="alert"><span>{failure}</span></p>
		{#if canReload}
			<button type="button" class="button" disabled={refreshing} onclick={refresh}>Try again</button>
		{/if}
	</div>
{/if}

<style>
	/* Host style variables (applied on :root by the bridge) win; these are the fallbacks, the card's own.
	   The --status-* and --accent-* colors are the ones statusColor (lib/utils/fieldColors.ts) answers,
	   copied from web/src/app.css (light and dark); no host variable replaces them. Its --text-muted
	   is the card's own muted text, set on .plan. */
	:global(:root) {
		color-scheme: light dark;
		--fallback-bg: #ffffff;
		--fallback-surface: #f4f3ef;
		--fallback-text: #1f1e1c;
		--fallback-muted: #66645e;
		--fallback-border: #d6d3cb;
		--fallback-ring: #2c6bd6;
		--fallback-danger: #a3271c;
		--fallback-danger-bg: #fbeceb;
		--fallback-info-bg: #eef2f8;
		--fallback-live: #2f7d4f;
		--status-blue: #2563eb;
		--accent-amber: #d97706;
		--accent-orange: #ea580c;
		--accent-gray: #6b7280;
		--accent-green: #16a34a;
	}
	:global(:root[data-theme='dark']) {
		--fallback-bg: #262624;
		--fallback-surface: #30302e;
		--fallback-text: #f2f0ea;
		--fallback-muted: #b0ada4;
		--fallback-border: #4a4945;
		--fallback-ring: #7aa7f5;
		--fallback-danger: #f1a199;
		--fallback-danger-bg: #44211e;
		--fallback-info-bg: #2b3340;
		--fallback-live: #6fc191;
		--status-blue: #4a9eff;
		--accent-amber: #fbbf24;
		--accent-orange: #fb923c;
		--accent-gray: #9ca3af;
		--accent-green: #4ade80;
	}
	@media (prefers-color-scheme: dark) {
		:global(:root:not([data-theme])) {
			--fallback-bg: #262624;
			--fallback-surface: #30302e;
			--fallback-text: #f2f0ea;
			--fallback-muted: #b0ada4;
			--fallback-border: #4a4945;
			--fallback-ring: #7aa7f5;
			--fallback-danger: #f1a199;
			--fallback-danger-bg: #44211e;
			--fallback-info-bg: #2b3340;
			--fallback-live: #6fc191;
			--status-blue: #4a9eff;
			--accent-amber: #fbbf24;
			--accent-orange: #fb923c;
			--accent-gray: #9ca3af;
			--accent-green: #4ade80;
		}
	}

	.plan {
		--bg: var(--color-background-primary, var(--fallback-bg));
		--surface: var(--color-background-secondary, var(--fallback-surface));
		--text: var(--color-text-primary, var(--fallback-text));
		--muted: var(--color-text-secondary, var(--fallback-muted));
		--border: var(--color-border-primary, var(--fallback-border));
		--ring: var(--color-ring-primary, var(--fallback-ring));
		--danger: var(--color-text-danger, var(--fallback-danger));
		--danger-bg: var(--color-background-danger, var(--fallback-danger-bg));
		--info-bg: var(--color-background-info, var(--fallback-info-bg));
		--live: var(--color-text-success, var(--fallback-live));
		--text-muted: var(--muted);
		--radius: var(--border-radius-md, 8px);
		--small: var(--font-text-xs-size, 0.75rem);
		--body: var(--font-text-sm-size, 0.875rem);
		--pad-x: 16px;

		box-sizing: border-box;
		display: flex;
		flex-direction: column;
		gap: 12px;
		padding: calc(14px + var(--inset-top, 0px)) 0 calc(14px + var(--inset-bottom, 0px));
		background: var(--bg);
		color: var(--text);
		font-family: var(--font-sans, system-ui, -apple-system, 'Segoe UI', Roboto, sans-serif);
		font-size: var(--body);
		line-height: 1.45;
		overflow-wrap: anywhere;
	}
	.plan :global(*) { box-sizing: border-box; }
	/* Fullscreen owns the viewport: the card scrolls inside it. */
	.plan.fullscreen { height: 100vh; height: 100dvh; overflow-y: auto; }
	/* Drawn inward: an outline around the whole viewport would fall outside it. */
	.plan.fullscreen:focus-visible { outline: 2px solid var(--ring); outline-offset: -2px; }
	.plan > * { flex: none; }
	p, h2, h3, ul { margin: 0; }

	.top, .notice, .note, .progress, .group, .failed > .button {
		margin-left: calc(var(--pad-x) + var(--inset-left, 0px));
		margin-right: calc(var(--pad-x) + var(--inset-right, 0px));
	}
	.top { display: flex; flex-wrap: wrap; align-items: flex-end; justify-content: space-between; gap: 6px 16px; }
	.heading { display: flex; flex-direction: column; gap: 2px; min-width: 0; }
	.eyebrow { display: flex; flex-wrap: wrap; align-items: baseline; gap: 8px; font-size: var(--small); color: var(--muted); }
	.ref { font-family: var(--font-mono, ui-monospace, SFMono-Regular, Menlo, Consolas, monospace); font-weight: var(--font-weight-semibold, 600); color: var(--text); letter-spacing: 0.01em; }
	.title { font-size: var(--font-heading-xs-size, 1.0625rem); line-height: 1.3; font-weight: var(--font-weight-semibold, 600); }

	.sync { display: flex; align-items: center; gap: 10px; min-height: 32px; margin-left: auto; font-size: var(--small); color: var(--muted); }
	.sync-status { display: inline-flex; align-items: center; gap: 6px; }
	.dot { width: 7px; height: 7px; border-radius: 50%; background: var(--live); }
	.dot.slowed { background: var(--muted); }

	.button {
		min-height: 32px;
		border: 1px solid var(--border);
		border-radius: var(--radius);
		color: var(--text);
		font: inherit;
		cursor: pointer;
	}
	.button { padding: 4px 12px; background: var(--surface); }
	.icon-button {
		flex: none;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 26px;
		height: 26px;
		padding: 0;
		border: 0;
		border-radius: var(--radius);
		background: transparent;
		color: inherit;
		cursor: pointer;
	}
	.button:hover:not(:disabled), .icon-button:hover:not(:disabled) { background: var(--surface); filter: brightness(0.97); }
	.plan :global(:disabled) { cursor: default; opacity: 0.6; }
	.plan :global(:focus-visible) { outline: 2px solid var(--ring); outline-offset: 2px; }

	.notice {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 8px;
		max-width: 46rem;
		padding: 4px 4px 4px 10px;
		border-radius: var(--radius);
		background: var(--info-bg);
	}
	.notice.error { background: var(--danger-bg); color: var(--danger); }
	.note { font-size: var(--small); color: var(--muted); }

	.pill { padding: 0 8px; border: 1px solid var(--border); border-radius: 999px; }
	.pill.archived { background: var(--surface); color: var(--text); font-weight: var(--font-weight-semibold, 600); }

	.progress { display: flex; flex-direction: column; gap: 6px; }
	.tally { font-weight: var(--font-weight-semibold, 600); font-variant-numeric: tabular-nums; }
	.none { color: var(--muted); }
	/* Done takes the live color whatever its name; an open entry takes pad's color for its
	   status name (--swatch), muted when pad has none for it. */
	.bar { display: flex; gap: 2px; height: 8px; overflow: hidden; border-radius: 999px; }
	.bar > span { flex-basis: 0; min-width: 4px; background: var(--swatch, var(--border)); }
	.bar > span[data-tone='done'] { background: var(--live); }
	.legend { display: flex; flex-wrap: wrap; gap: 4px 12px; padding: 0; list-style: none; font-size: var(--small); color: var(--muted); }
	.legend li { display: inline-flex; align-items: center; gap: 4px; }
	.legend i { width: 8px; height: 8px; border-radius: 2px; background: var(--swatch, var(--border)); }
	.legend li[data-tone='done'] i { background: var(--live); }
	.legend li[data-tone='abandoned'] i { border: 1px solid var(--muted); background: transparent; }
	.legend b { font-weight: var(--font-weight-semibold, 600); font-variant-numeric: tabular-nums; }

	.group { display: flex; flex-direction: column; gap: 4px; }
	.group-head { font-size: var(--small); font-weight: var(--font-weight-semibold, 600); color: var(--muted); }
	.rows { padding: 0; list-style: none; border: 1px solid var(--border); border-radius: var(--radius); }
	.row {
		display: grid;
		grid-template-columns: 6.5rem 5rem minmax(0, 1fr) minmax(0, auto);
		align-items: baseline;
		gap: 2px 8px;
		padding: 6px 10px;
		border-top: 1px solid var(--border);
	}
	.row:first-child { border-top: 0; }
	.state { justify-self: start; max-width: 100%; padding: 0 8px; border: 1px solid var(--border); border-radius: 999px; background: var(--surface); font-size: var(--small); }
	/* The app's status pill (CommandPalette): a faint tint, and the color mixed into the text so it reads. */
	.state.tinted {
		border-color: transparent;
		background: color-mix(in srgb, var(--pill) 15%, transparent);
		color: color-mix(in srgb, var(--pill) 55%, var(--text));
	}
	.main { display: flex; flex-direction: column; min-width: 0; }
	.sub { font-size: var(--small); color: var(--muted); }
	.sub.blocked { color: var(--danger); }
	.who { justify-self: end; font-size: var(--small); color: var(--muted); text-align: right; }

	/* Delivered work steps back: muted text beside its live-colored pill. */
	.row.done .item-title, .row.done .ref { color: var(--muted); }
	/* Closed without delivering never looks delivered: dashed, unfilled and struck. */
	.row.abandoned .state { border-style: dashed; background: transparent; color: var(--muted); }
	.row.abandoned .item-title, .row.abandoned .ref { color: var(--muted); }
	.row.abandoned .item-title { text-decoration: line-through; text-decoration-color: var(--muted); }

	/* A phone has no room for four columns: the title takes its own line. */
	@media (max-width: 30rem) {
		.row { grid-template-columns: auto minmax(0, 1fr) minmax(0, auto); }
		.main { grid-column: 1 / -1; grid-row: 2; }
		.state { grid-column: 1; grid-row: 1; }
		.row > .ref { grid-column: 2; grid-row: 1; }
		.who { grid-column: 3; grid-row: 1; }
	}

	.failed { align-items: flex-start; }
	.failed .notice { padding: 6px 10px; }

	@media (pointer: coarse) {
		.button { min-height: 40px; }
		.icon-button { width: 36px; height: 36px; }
	}
	@media (prefers-reduced-motion: no-preference) {
		.button, .icon-button { transition: background-color 120ms, border-color 120ms, color 120ms; }
	}
</style>
