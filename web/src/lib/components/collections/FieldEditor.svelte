<script lang="ts" module>
	/** Minimal collection summary passed down from the modal for the relation picker. */
	export interface CollectionOption {
		slug: string;
		name: string;
		icon?: string;
	}
</script>

<script lang="ts">
	import { isRelationType } from '#lib/items/relationFieldTypes.ts';
	import {
		FIELD_TYPES,
		slugifyKey,
		typeSupportsDefault,
		type EditableField
	} from './field-editor-types';

	interface Props {
		/** The field being edited. Mutated in place via bindings. */
		field: EditableField;
		/** Position in the parent list (0-based). */
		index: number;
		/** Total number of fields in the parent list (used to disable reorder buttons at ends). */
		total: number;
		/**
		 * Whether this is a new (unsaved) field. Controls:
		 * - Label input placeholder ("Field name" vs "Field label")
		 * - Whether the Key input row is shown (new fields only)
		 * - Whether the key auto-syncs from the label (new + untouched only)
		 */
		isNew?: boolean;
		/**
		 * Optional inline validation error for the key input. Set by the parent
		 * modal based on structural validation + duplicate detection. Only
		 * surfaced when `isNew` is true.
		 */
		keyError?: string | null;
		/**
		 * List of workspace collections, used to populate the relation target
		 * dropdown when the field type is `relation`. The parent modal fetches
		 * these once on open and passes them down. Undefined or empty = the
		 * picker renders an empty-state hint.
		 */
		collections?: CollectionOption[];
		/**
		 * Which field key is the "done" field for the collection (TASK-604).
		 * This comes from settings.board_group_by via the parent modal. When
		 * this field's key matches activeDoneField, its terminal markings
		 * actually drive backend done-detection. For every other select
		 * field the markings are still editable (so users can pre-configure
		 * and then switch the board's group-by to activate them) but the
		 * column header renders as "Saved" instead of "Active".
		 */
		activeDoneField?: string;
		/** Optional: parent provides a move-up handler. If omitted, the button is hidden. */
		onmoveup?: () => void;
		/** Optional: parent provides a move-down handler. If omitted, the button is hidden. */
		onmovedown?: () => void;
		/** Remove this field from the parent list. */
		onremove: () => void;
	}

	let {
		field = $bindable(),
		index,
		total,
		isNew = false,
		keyError = null,
		collections = [],
		activeDoneField = 'status',
		onmoveup,
		onmovedown,
		onremove
	}: Props = $props();

	const showReorder = $derived(onmoveup !== undefined && onmovedown !== undefined);
	const isSelectType = $derived(field.type === 'select' || field.type === 'multi_select');

	// Terminal-option toggle: available on any select/multi_select field
	// that has at least one option. Marking an option as terminal persists
	// it on the FieldDef's terminal_options.
	const showsTerminalColumn = $derived(isSelectType && field.options.length > 0);

	// Which field drives done-detection for this collection (TASK-604).
	// When this field IS the active done field, its terminal markings are
	// live. Otherwise they're saved on the schema but dormant — a hint to
	// the user explains what needs to change to activate them.
	// Restricted to `select` (not multi_select) to match the backend
	// DoneFieldKey() resolution rule.
	const isActiveDoneField = $derived(field.type === 'select' && field.key === activeDoneField);

	// Auto-derive the key from the label for new fields, unless the user has
	// manually edited the key. Once `keyTouched` flips to true the user owns
	// the key verbatim. We use explicit handlers rather than a $effect so the
	// data flow is visible at the call site.
	function onLabelInput() {
		if (isNew && !field.keyTouched) {
			field.key = slugifyKey(field.label);
		}
	}

	function onKeyInput() {
		// Any manual edit in the key input takes ownership — stop auto-sync.
		field.keyTouched = true;
	}

	// Markings are keyed by option VALUE, so an edited option must carry its
	// terminal, abandoned and waiting marks to the new value (#1468):
	// a plain bind left them on the old value, which the save then filtered
	// out, silently un-marking a renamed "cancelled" and counting it shipped.
	function renameOption(optIndex: number, next: string) {
		const prev = field.options[optIndex];
		field.options[optIndex] = next;
		if (prev === next) return;
		for (const marks of [field.terminalOptions, field.abandonedOptions, field.awaitsHumanOptions]) {
			const at = marks.indexOf(prev);
			if (at < 0) continue;
			// Another row may still hold the old value; its marking stays.
			if (field.options.includes(prev)) continue;
			if (marks.includes(next)) marks.splice(at, 1);
			else marks[at] = next;
		}
	}

	function removeOption(optIndex: number) {
		field.options.splice(optIndex, 1);
		// TASK-2187: the save reads a rename as originalOptions[i] → options[i],
		// by POSITION, so a removal that left originalOptions alone shifted
		// every later option onto the one before it: removing "b" of [a, b, c]
		// sent b→c, and the server moved every "b" item to "c". Removing the
		// original slot too keeps the two aligned, so a removal stays a
		// removal. An option added this session sits past originalOptions and
		// has no original slot.
		if (optIndex < field.originalOptions.length) field.originalOptions.splice(optIndex, 1);
	}

	function addOption() {
		field.options.push('');
	}

	function toggleTerminal(option: string) {
		const idx = field.terminalOptions.indexOf(option);
		if (idx >= 0) {
			field.terminalOptions.splice(idx, 1);
			// An option that no longer closes an item cannot close it without
			// delivering either: the server refuses abandoned_options outside
			// terminal_options (BUG-2347).
			const ab = field.abandonedOptions.indexOf(option);
			if (ab >= 0) field.abandonedOptions.splice(ab, 1);
		} else {
			field.terminalOptions.push(option);
			// A closed item is not waiting on anyone: the server refuses a
			// terminal value in awaits_human_options (TASK-4643).
			const w = field.awaitsHumanOptions.indexOf(option);
			if (w >= 0) field.awaitsHumanOptions.splice(w, 1);
		}
	}

	function isTerminal(option: string): boolean {
		return field.terminalOptions.includes(option);
	}

	// "Counts as abandoned" (BUG-2347): a terminal option that closes an item
	// WITHOUT delivering it (cancelled, rejected, overturned…). The changelog,
	// standup and report throughput leave those items out. Offered only on a
	// terminal option.
	function toggleAbandoned(option: string) {
		const idx = field.abandonedOptions.indexOf(option);
		if (idx >= 0) {
			field.abandonedOptions.splice(idx, 1);
		} else {
			field.abandonedOptions.push(option);
		}
	}

	function isAbandoned(option: string): boolean {
		return field.abandonedOptions.includes(option);
	}

	// "Waits on a person" (TASK-4643): a non-terminal option that means the
	// item is waiting on someone (needs review, awaiting reply…). Offered only
	// on a non-terminal option; marking an option terminal clears it.
	function toggleAwaitsHuman(option: string) {
		const idx = field.awaitsHumanOptions.indexOf(option);
		if (idx >= 0) {
			field.awaitsHumanOptions.splice(idx, 1);
		} else {
			field.awaitsHumanOptions.push(option);
		}
	}

	function isAwaitsHuman(option: string): boolean {
		return field.awaitsHumanOptions.includes(option);
	}

	// ── Advanced section ─────────────────────────────────────────────────────
	// Contains: required, default value, suffix (number only), relation target.
	// Auto-expanded when the field already has any advanced value configured so
	// the user sees what's set without hunting for it. The user can still
	// collapse manually; the state is local to this component instance.

	const hasAdvancedValues = $derived(
		!!field.required ||
			field.default !== undefined ||
			!!field.suffix ||
			!!field.collection
	);
	let showAdvanced = $state(false);
	// Sync once on mount (and after field identity changes): open if the field
	// has any pre-set advanced value. Tracked by `field.key` so reopening the
	// modal or switching field order doesn't clobber the user's manual toggle.
	//
	// PLAIN variable, not $state (TASK-2186): it is edge-detection read AND
	// written inside the effect below, and as $state that made the effect
	// self-invalidating. Under Svelte 5.55 that wedged both collection modals
	// after the first keystroke in a new field's label (key stuck at one
	// letter, "+ Add field" dead, the dialog unclosable). Svelte 5.56 happened
	// to stop it; this stops it whatever the runtime does. The same class as
	// CreateCollectionModal's prevOpen (BUG-1687).
	let lastSyncedKey: string | undefined = undefined;
	$effect.pre(() => {
		if (field.key !== lastSyncedKey) {
			lastSyncedKey = field.key;
			showAdvanced = hasAdvancedValues;
		}
	});

	// Default-value support depends on type. See typeSupportsDefault() for
	// the full rules. We read through the shared helper so the gating logic
	// in both modals' save paths matches the UI.
	const supportsDefault = $derived(typeSupportsDefault(field.type));

	// BOTH relation types (U4). The "Relates to" picker below declares WHERE
	// the referenced items live, which is identical for one reference and for a
	// list of them — cardinality is a property of the VALUE. Without this the
	// schema editor offers `multi_relation` in the type dropdown (FIELD_TYPES)
	// and then gives no way to say what it points at, so every field declared
	// through the UI would be refused on its first write with `target_missing`.
	const isRelation = $derived(isRelationType(field.type));
	const isNumber = $derived(field.type === 'number');
	const isCheckboxType = $derived(field.type === 'checkbox');
	const isSelectSingle = $derived(field.type === 'select');

	// Computed fields are read-only — they're populated by the server / agent,
	// not the user. We still render them, but disable the advanced controls.
	const isComputed = $derived(!!field.computed);

	// A json field (Pad's own Playbooks.arguments is one) is LOCKED to its
	// type (TASK-2194, audit C123). The dropdown used to omit json, so such a
	// field rendered a blank type select, and touching it could only convert
	// a structured field to a scalar type, after which its array and object
	// values failed validation on the next full save. It is not offered for a
	// new field either: the editor has no way to edit a json value, so the
	// API and CLI are where such a field is declared.
	const isJsonType = $derived(field.type === 'json');

	// `field.default` is polymorphic (string | number | boolean). We use typed
	// handlers to keep the serialized value in the right shape.
	function onDefaultTextInput(e: Event) {
		const v = (e.currentTarget as HTMLInputElement).value;
		field.default = v === '' ? undefined : v;
	}
	function onDefaultNumberInput(e: Event) {
		// Keep the raw string in field.default while editing. Coercing to
		// Number on every keystroke destroys partial states like "-" or
		// "1." (Number("1.") === 1, so the dot gets erased and users can't
		// type decimals). `coerceDefault` converts the string to a number
		// at save time, dropping garbage values.
		const v = (e.currentTarget as HTMLInputElement).value;
		field.default = v === '' ? undefined : v;
	}
	function onDefaultDateInput(e: Event) {
		const v = (e.currentTarget as HTMLInputElement).value;
		field.default = v === '' ? undefined : v;
	}
	function onDefaultCheckboxInput(e: Event) {
		field.default = (e.currentTarget as HTMLInputElement).checked;
	}
	function onDefaultSelectInput(e: Event) {
		const v = (e.currentTarget as HTMLSelectElement).value;
		field.default = v === '' ? undefined : v;
	}
	function onSuffixInput(e: Event) {
		const v = (e.currentTarget as HTMLInputElement).value;
		field.suffix = v === '' ? undefined : v;
	}
	function onCollectionInput(e: Event) {
		const v = (e.currentTarget as HTMLSelectElement).value;
		field.collection = v === '' ? undefined : v;
	}
	function onRequiredInput(e: Event) {
		// Keep undefined rather than `false` so save payloads stay compact and
		// round-trip-compatible with existing schemas.
		field.required = (e.currentTarget as HTMLInputElement).checked || undefined;
	}

	// Coerce `field.default` to a string for text/number/date/select inputs.
	const defaultAsString = $derived.by(() => {
		if (field.default === undefined || field.default === null) return '';
		if (typeof field.default === 'string') return field.default;
		if (typeof field.default === 'number') return String(field.default);
		return '';
	});
	const defaultAsBool = $derived(field.default === true);
	// <input type="date"> only accepts a YYYY-MM-DD value; an RFC3339
	// datetime like "2026-01-01T10:00:00Z" would render blank and mislead
	// the user into thinking there is no default. We truncate for display
	// only — the underlying field.default stays untouched until the user
	// actually picks a new date.
	const dateDefaultDisplay = $derived.by(() => {
		if (typeof field.default !== 'string') return '';
		const m = /^(\d{4}-\d{2}-\d{2})/.exec(field.default);
		return m ? m[1] : '';
	});
</script>

<div class="field-card">
	<div class="field-card-header">
		{#if showReorder}
			<div class="field-drag-handle">
				<button
					class="reorder-btn"
					type="button"
					disabled={index === 0}
					onclick={onmoveup}
					title="Move up"
					aria-label="Move field up"
				>&#9650;</button>
				<button
					class="reorder-btn"
					type="button"
					disabled={index === total - 1}
					onclick={onmovedown}
					title="Move down"
					aria-label="Move field down"
				>&#9660;</button>
			</div>
		{/if}
		<input aria-label={isNew ? 'Field name' : 'Field label'}
			class="field-label-input"
			type="text"
			bind:value={field.label}
			oninput={onLabelInput}
			placeholder={isNew ? 'Field name' : 'Field label'}
		/>
		{#if isJsonType}
			<select aria-label="Field type" class="field-type-select" value="json" disabled title="A json field keeps its type: its values are structured, and another type would refuse them">
				<option value="json">json</option>
			</select>
		{:else}
			<select aria-label="Field type" class="field-type-select" bind:value={field.type} title="Field type">
				{#each FIELD_TYPES as ft (ft)}
					<option value={ft}>{ft.replace('_', ' ')}</option>
				{/each}
			</select>
		{/if}
		<button
			class="field-remove-btn"
			type="button"
			onclick={onremove}
			title="Remove field"
			aria-label="Remove field"
		>&#10005;</button>
	</div>

	{#if isNew}
		<!--
			Key row lives outside the header flex so the header stays
			baseline-aligned at a fixed height regardless of whether a
			key row is present. Full-width block below the header.
		-->
		<div class="field-key-block">
			<span class="field-key-prefix" aria-hidden="true">key</span>
			<input
				class="field-key-input"
				class:has-error={!!keyError}
				type="text"
				bind:value={field.key}
				oninput={onKeyInput}
				placeholder="auto-generated from name"
				spellcheck="false"
				autocomplete="off"
				aria-label="Field key"
				aria-invalid={!!keyError}
			/>
		</div>
		{#if keyError}
			<div class="field-key-error" role="alert">{keyError}</div>
		{:else if field.keyTouched}
			<div class="field-key-hint">Keys can't be changed after save.</div>
		{/if}
	{/if}

	{#if isJsonType}
		<div class="field-computed-badge field-json-badge" title="Its values are structured (lists and objects), written through the API or the CLI. The type can't be changed here.">
			<span class="computed-dot" aria-hidden="true"></span>
			<span>structured (json), type locked</span>
		</div>
	{/if}

	{#if isComputed}
		<div class="field-computed-badge" title="Computed fields are populated by the server and can't be configured here.">
			<span class="computed-dot" aria-hidden="true"></span>
			<span>computed</span>
		</div>
	{/if}

	{#if isSelectType}
		<div class="field-options">
			{#if showsTerminalColumn}
				<div class="options-col-headers">
					<span class="options-col-label">Options</span>
					<span
						class="options-col-terminal-group"
						title={isActiveDoneField
							? 'Mark options that mean "done" or "closed". These values drive ' +
								'dashboard filtering, progress bars, and changelog because this field is ' +
								'the collection\u2019s board group-by.'
							: 'Saved terminal markings. They don\u2019t drive aggregation right now — ' +
								'this field isn\u2019t the collection\u2019s board group-by. Set this ' +
								'field in the Display tab\u2019s "Board group by" to activate them.'}
					>
						<span class="options-col-terminal">Done?</span>
						{#if isActiveDoneField}
							<span class="done-pill done-pill--active">Active</span>
						{:else}
							<span class="done-pill done-pill--saved">Saved</span>
						{/if}
					</span>
					<span
						class="options-col-abandoned"
						title="Mark a terminal option that closes an item WITHOUT delivering it (cancelled, rejected, overturned…). The changelog, standup and reports leave those items out of completed work."
						><span class="options-col-full">Abandoned?</span><span
							class="options-col-short"
							aria-hidden="true">Abnd?</span
						></span
					>
					<span
						class="options-col-waits"
						title="Mark an open option that means the item is waiting on a person (needs review, awaiting a reply…). Not offered on a terminal option."
						>Waits?</span
					>
					<span class="options-col-spacer"></span>
				</div>
				{#if !isActiveDoneField}
					<p class="done-field-hint">
						Markings are saved. Switch the board group-by to
						<code>{field.key}</code> to make them drive done-detection.
					</p>
				{/if}
			{/if}
			<div class="options-rows">
				{#each field.options as _opt, oi (oi)}
					<div
						class="option-row"
						class:option-terminal={isTerminal(field.options[oi])}
					>
						<input aria-label="Option name"
							class="option-name-input"
							type="text"
							value={field.options[oi]}
							oninput={(e) => renameOption(oi, e.currentTarget.value)}
							placeholder="option name"
						/>
						<button
							class="option-done-toggle"
							class:active={isTerminal(field.options[oi])}
							type="button"
							onclick={() => toggleTerminal(field.options[oi])}
							title={isTerminal(field.options[oi])
								? 'Marked as terminal (click to unmark)'
								: 'Mark as terminal — items with this value are considered done / closed'}
							aria-label={isTerminal(field.options[oi])
								? `Unmark ${field.options[oi]} as terminal`
								: `Mark ${field.options[oi]} as terminal`}
						>
							{#if isTerminal(field.options[oi])}
								<svg width="16" height="16" viewBox="0 0 16 16" fill="none">
									<rect
										x="1"
										y="1"
										width="14"
										height="14"
										rx="3"
										fill="currentColor"
										opacity="0.15"
										stroke="currentColor"
										stroke-width="1.5"
									/>
									<path
										d="M4.5 8L7 10.5L11.5 5.5"
										stroke="currentColor"
										stroke-width="1.8"
										stroke-linecap="round"
										stroke-linejoin="round"
									/>
								</svg>
							{:else}
								<svg width="16" height="16" viewBox="0 0 16 16" fill="none">
									<rect
										x="1.5"
										y="1.5"
										width="13"
										height="13"
										rx="2.5"
										stroke="currentColor"
										stroke-width="1"
										opacity="0.4"
									/>
								</svg>
							{/if}
						</button>
						{#if showsTerminalColumn}
							{#if isTerminal(field.options[oi])}
								<button
									class="option-abandoned-toggle"
									class:active={isAbandoned(field.options[oi])}
									type="button"
									aria-pressed={isAbandoned(field.options[oi])}
									onclick={() => toggleAbandoned(field.options[oi])}
									title={isAbandoned(field.options[oi])
										? 'Counts as abandoned: left out of the changelog and completed work (click to unmark)'
										: 'Mark as abandoned: this value closes an item without delivering it'}
									aria-label={isAbandoned(field.options[oi])
										? `Unmark ${field.options[oi]} as abandoned`
										: `Mark ${field.options[oi]} as abandoned`}
								>&#10007;</button>
							{:else}
								<span class="option-abandoned-placeholder" aria-hidden="true"></span>
							{/if}
							{#if isTerminal(field.options[oi])}
								<span class="option-waits-placeholder" aria-hidden="true"></span>
							{:else}
								<button
									class="option-waits-toggle"
									class:active={isAwaitsHuman(field.options[oi])}
									type="button"
									aria-pressed={isAwaitsHuman(field.options[oi])}
									onclick={() => toggleAwaitsHuman(field.options[oi])}
									title={isAwaitsHuman(field.options[oi])
										? 'Waits on a person: an item with this value is waiting on someone (click to unmark)'
										: 'Mark as waiting on a person: an item with this value is waiting on someone'}
									aria-label={isAwaitsHuman(field.options[oi])
										? `Unmark ${field.options[oi]} as waiting on a person`
										: `Mark ${field.options[oi]} as waiting on a person`}
								>
									<svg width="14" height="14" viewBox="0 0 16 16" fill="none" aria-hidden="true">
										<circle cx="8" cy="8" r="6.25" stroke="currentColor" stroke-width="1.5" />
										<path d="M8 4.75V8L10.25 9.5" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" />
									</svg>
								</button>
							{/if}
						{/if}
						<button
							class="option-remove-btn"
							type="button"
							onclick={() => removeOption(oi)}
							title="Remove option"
							aria-label="Remove option"
						>&#10005;</button>
					</div>
				{/each}
			</div>
			<button class="option-add-btn" type="button" onclick={addOption}>+ Add option</button>
		</div>
	{/if}

	<div class="field-advanced">
		<button
			type="button"
			class="advanced-toggle"
			onclick={() => (showAdvanced = !showAdvanced)}
			aria-expanded={showAdvanced}
		>
			<span class="advanced-chevron" class:open={showAdvanced} aria-hidden="true">
				<svg width="10" height="10" viewBox="0 0 10 10" fill="none">
					<path d="M3 2L7 5L3 8" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>
				</svg>
			</span>
			<span>Advanced</span>
			{#if hasAdvancedValues && !showAdvanced}
				<span class="advanced-badge" aria-label="Field has advanced settings configured">●</span>
			{/if}
		</button>

		{#if showAdvanced}
			<div class="advanced-content">
				<!-- Required -->
				<label class="advanced-row advanced-row--inline">
					<input
						type="checkbox"
						checked={!!field.required}
						onchange={onRequiredInput}
						disabled={isComputed}
					/>
					<span class="advanced-label">Required</span>
					<span class="advanced-hint">Item can't be saved without a value.</span>
				</label>

				<!-- Default value (type-appropriate) -->
				{#if supportsDefault}
					<div class="advanced-row">
						<span class="advanced-label" id="default-label-{field.key || index}">Default value</span>
						{#if isCheckboxType}
							<label class="advanced-inline-check">
								<input
									type="checkbox"
									checked={defaultAsBool}
									onchange={onDefaultCheckboxInput}
									disabled={isComputed}
								/>
								<span>Checked by default</span>
							</label>
							<!--
								Checkbox defaults are tri-state at the schema level:
								no default / default false / default true. The
								checkbox itself only toggles between true and false,
								so we need an explicit "Clear" affordance to get
								back to `undefined`. Shown only when a value is set.
							-->
							{#if field.default !== undefined}
								<button
									type="button"
									class="advanced-clear"
									onclick={() => (field.default = undefined)}
									disabled={isComputed}
									title="Remove the default — new items won't have this field pre-filled."
								>Clear</button>
							{/if}
						{:else if isSelectSingle}
							<select
								class="advanced-input"
								value={defaultAsString}
								onchange={onDefaultSelectInput}
								disabled={isComputed}
								aria-labelledby="default-label-{field.key || index}"
							>
								<option value="">— none —</option>
								{#each field.options.filter(Boolean) as opt, oi (oi)}
									<option value={opt}>{opt}</option>
								{/each}
							</select>
						{:else if isNumber}
							<input
								class="advanced-input"
								type="number"
								value={defaultAsString}
								oninput={onDefaultNumberInput}
								disabled={isComputed}
								placeholder="e.g. 0"
								aria-labelledby="default-label-{field.key || index}"
							/>
						{:else if field.type === 'date'}
							<input
								class="advanced-input"
								type="date"
								value={dateDefaultDisplay}
								oninput={onDefaultDateInput}
								disabled={isComputed}
								aria-labelledby="default-label-{field.key || index}"
							/>
						{:else}
							<input
								class="advanced-input"
								type={field.type === 'url' ? 'url' : 'text'}
								value={defaultAsString}
								oninput={onDefaultTextInput}
								disabled={isComputed}
								placeholder={field.type === 'url' ? 'https://...' : 'Empty = no default'}
								aria-labelledby="default-label-{field.key || index}"
							/>
						{/if}
					</div>
				{/if}

				<!-- Suffix (number only) -->
				{#if isNumber}
					<div class="advanced-row">
						<span class="advanced-label" id="suffix-label-{field.key || index}">Suffix</span>
						<input
							class="advanced-input advanced-input--short"
							type="text"
							value={field.suffix ?? ''}
							oninput={onSuffixInput}
							disabled={isComputed}
							placeholder="hrs, %, kg…"
							maxlength="8"
							aria-labelledby="suffix-label-{field.key || index}"
						/>
						<span class="advanced-hint">Shown next to the number when rendered.</span>
					</div>
				{/if}

				<!-- Relation target (relation only) -->
				{#if isRelation}
					<div class="advanced-row">
						<span class="advanced-label" id="relation-label-{field.key || index}">Relates to</span>
						{#if collections.length === 0}
							<span class="advanced-hint advanced-hint--alone">
								No collections available to link. Create another collection first.
							</span>
						{:else}
							<select
								class="advanced-input"
								value={field.collection ?? ''}
								onchange={onCollectionInput}
								disabled={isComputed}
								aria-labelledby="relation-label-{field.key || index}"
							>
								<option value="">— pick a collection —</option>
								{#each collections as c (c.slug)}
									<option value={c.slug}>
										{c.icon ? `${c.icon} ` : ''}{c.name}
									</option>
								{/each}
							</select>
						{/if}
					</div>
				{/if}
			</div>
		{/if}
	</div>
</div>

<style>
	.field-card {
		background: var(--bg-tertiary);
		border: 1px solid var(--border);
		border-radius: var(--radius);
		overflow: hidden;
	}

	.field-card-header {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-3) var(--space-3);
	}

	.field-drag-handle {
		display: flex;
		flex-direction: column;
		gap: 1px;
		flex-shrink: 0;
	}

	.reorder-btn {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 0.6em;
		cursor: pointer;
		padding: 2px var(--space-1);
		line-height: 1.2;
		border-radius: var(--radius-sm);
	}

	.reorder-btn:hover:not(:disabled) {
		color: var(--text-primary);
		background: var(--bg-hover);
	}

	.reorder-btn:disabled {
		opacity: 0.25;
		cursor: default;
	}

	.field-label-input {
		flex: 1;
		min-width: 0;
		padding: var(--space-1) var(--space-2);
		background: var(--bg-secondary);
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		font-size: 0.9em;
		font-weight: 500;
		color: var(--text-primary);
	}

	.field-label-input:hover {
		border-color: var(--border);
	}

	.field-label-input:focus {
		border-color: var(--accent-blue);
	}

	/* ── Key block (new fields only) ───────────────────────────────────────── */

	/*
	 * Full-width row below the header. Lives outside the header flex so
	 * the label / type-select / remove-button baseline stays consistent
	 * regardless of whether a key row is present.
	 */
	.field-key-block {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: 0 var(--space-3) var(--space-2);
		margin-top: calc(var(--space-3) * -1 + var(--space-1));
	}

	.field-key-prefix {
		font-size: 0.68em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
		font-family: var(--font-mono);
		width: 28px;
		text-align: right;
		flex-shrink: 0;
	}

	.field-key-input {
		flex: 1;
		min-width: 0;
		padding: 2px var(--space-2);
		background: transparent;
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		font-size: 0.78em;
		font-family: var(--font-mono);
		color: var(--text-muted);
	}

	.field-key-input:hover {
		border-color: var(--border);
		background: var(--bg-secondary);
	}

	.field-key-input:focus {
		border-color: var(--accent-blue);
		background: var(--bg-secondary);
		color: var(--text-primary);
	}

	.field-key-input.has-error {
		border-color: var(--accent-red);
		background: color-mix(in srgb, var(--accent-red) 4%, transparent);
	}

	.field-key-error,
	.field-key-hint {
		padding: 0 var(--space-3) var(--space-2);
		padding-left: calc(var(--space-3) + 28px + var(--space-2));
		font-size: 0.72em;
	}

	.field-key-error {
		color: var(--accent-red);
	}

	.field-key-hint {
		color: var(--text-muted);
		font-style: italic;
	}

	.field-type-select {
		padding: var(--space-1) var(--space-2);
		background: var(--bg-secondary);
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		font-size: 0.82em;
		color: var(--text-primary);
		cursor: pointer;
		flex-shrink: 0;
	}

	.field-type-select:disabled {
		opacity: 0.75;
		cursor: not-allowed;
	}
	.field-type-select:hover {
		border-color: var(--border);
	}

	.field-type-select:focus {
		border-color: var(--accent-blue);
	}

	.field-remove-btn {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 0.82em;
		cursor: pointer;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
		line-height: 1;
		flex-shrink: 0;
	}

	.field-remove-btn:hover {
		color: var(--accent-red);
		background: color-mix(in srgb, var(--accent-red) 10%, transparent);
	}

	/* ── Options area (select / multi_select) ──────────────────────────────── */

	.field-options {
		border-top: 1px solid var(--border);
		padding: var(--space-3) var(--space-3) var(--space-3) calc(var(--space-3) + 28px);
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
	}

	.options-col-headers {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding-bottom: var(--space-1);
	}

	.options-col-label {
		flex: 1;
		font-size: 0.72em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
	}

	.options-col-terminal-group {
		display: inline-flex;
		align-items: center;
		gap: var(--space-1);
	}

	.options-col-terminal {
		width: 40px;
		text-align: center;
		font-size: 0.72em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
	}

	.done-pill {
		font-size: 0.62em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.04em;
		padding: 1px 6px;
		border-radius: 999px;
		border: 1px solid transparent;
	}

	.done-pill--active {
		color: var(--accent-green, #22c55e);
		background: color-mix(in srgb, var(--accent-green, #22c55e) 14%, transparent);
		border-color: color-mix(in srgb, var(--accent-green, #22c55e) 30%, transparent);
	}

	.done-pill--saved {
		color: var(--text-muted);
		background: color-mix(in srgb, var(--text-muted) 10%, transparent);
	}

	.done-field-hint {
		margin: 0 0 var(--space-1);
		font-size: 0.72em;
		line-height: 1.4;
		color: var(--text-muted);
		font-style: italic;
	}

	.done-field-hint code {
		font-family: var(--font-mono);
		font-style: normal;
		padding: 0 4px;
		background: var(--bg-secondary);
		border-radius: var(--radius-sm);
		color: var(--text-secondary);
	}

	.options-col-spacer {
		width: 22px;
		flex-shrink: 0;
	}

	.options-rows {
		display: flex;
		flex-direction: column;
		gap: var(--space-1);
	}

	.option-row {
		display: flex;
		align-items: center;
		gap: var(--space-2);
	}

	.option-row.option-terminal .option-name-input {
		border-color: color-mix(in srgb, var(--accent-green, #22c55e) 30%, var(--border));
		background: color-mix(in srgb, var(--accent-green, #22c55e) 4%, var(--bg-secondary));
	}

	.option-name-input {
		flex: 1;
		min-width: 0;
		padding: var(--space-1) var(--space-2);
		background: var(--bg-secondary);
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		font-size: 0.85em;
		color: var(--text-primary);
	}

	.option-name-input:hover {
		border-color: var(--border);
	}

	.option-name-input:focus {
		border-color: var(--accent-blue);
	}

	.option-done-toggle {
		width: 40px;
		display: flex;
		align-items: center;
		justify-content: center;
		background: none;
		border: none;
		color: var(--text-muted);
		cursor: pointer;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
		flex-shrink: 0;
		transition: color 0.15s;
	}

	.option-done-toggle:hover {
		color: var(--text-secondary);
	}

	.option-done-toggle.active {
		color: var(--accent-green, #22c55e);
	}

	/* Header labels are wider than the 40px toggles: each column takes its
	   label's width, and the row cells below match it, so "Abandoned?" and
	   "Waits?" never overlap (TASK-4643). */
	.options-col-abandoned,
	.options-col-waits {
		white-space: nowrap;
		flex-shrink: 0;
		text-align: center;
		font-size: 0.75em;
		color: var(--text-muted);
	}

	.options-col-abandoned,
	.option-abandoned-toggle,
	.option-abandoned-placeholder {
		width: 64px;
		flex-shrink: 0;
	}

	.options-col-waits,
	.option-waits-toggle,
	.option-waits-placeholder {
		width: 44px;
		flex-shrink: 0;
	}

	/* The compact header label only shows on narrow viewports (below). */
	.options-col-short {
		display: none;
	}

	/* Phone widths: the 28px indent and the wide Abandoned? column left the
	   option name ~75px, cutting off "needs-review" and "in-progress"
	   (TASK-4643). Drop the indent, tighten the gaps, and shorten the
	   Abandoned? header to "Abnd?" (the full label stays for screen readers
	   and in the title) so the column can shrink to the Waits? width. */
	@media (max-width: 640px) {
		.field-options {
			padding-left: var(--space-3);
		}

		.options-col-headers,
		.option-row {
			gap: var(--space-1);
		}

		.options-col-abandoned,
		.option-abandoned-toggle,
		.option-abandoned-placeholder {
			width: 44px;
		}

		/* Header and rows end on the same width, so the Abnd? and Waits?
		   headers sit over their toggles; DONE? takes only its text width so
		   the header row fits at 360px. */
		.options-col-spacer,
		.option-remove-btn {
			width: 20px;
		}

		.options-col-terminal {
			width: auto;
		}

		.done-pill {
			padding: 1px 4px;
		}

		.options-col-full {
			position: absolute;
			width: 1px;
			height: 1px;
			padding: 0;
			margin: -1px;
			overflow: hidden;
			clip: rect(0, 0, 0, 0);
			white-space: nowrap;
			border: 0;
		}

		.options-col-short {
			display: inline;
		}
	}

	.option-abandoned-toggle {
		background: none;
		border: none;
		color: var(--text-muted);
		opacity: 0.5;
		cursor: pointer;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
		transition:
			color 0.15s,
			opacity 0.15s;
	}

	.option-abandoned-toggle:hover {
		opacity: 1;
	}

	.option-abandoned-toggle.active {
		color: var(--accent-red, #ef4444);
		opacity: 1;
	}

	.option-waits-toggle {
		display: flex;
		align-items: center;
		justify-content: center;
		background: none;
		border: none;
		color: var(--text-muted);
		opacity: 0.5;
		cursor: pointer;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
		transition:
			color 0.15s,
			opacity 0.15s;
	}

	.option-waits-toggle:hover {
		opacity: 1;
	}

	.option-waits-toggle.active {
		color: var(--accent-amber, #f59e0b);
		opacity: 1;
	}

	.option-remove-btn {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 0.75em;
		cursor: pointer;
		padding: var(--space-1);
		border-radius: var(--radius-sm);
		line-height: 1;
		flex-shrink: 0;
		opacity: 0;
		transition: opacity 0.1s;
	}

	.option-row:hover .option-remove-btn {
		opacity: 1;
	}

	.option-remove-btn:hover {
		color: var(--accent-red);
		background: color-mix(in srgb, var(--accent-red) 10%, transparent);
	}

	.option-add-btn {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 0.82em;
		cursor: pointer;
		padding: var(--space-1) var(--space-2);
		border-radius: var(--radius-sm);
		text-align: left;
		width: fit-content;
	}

	.option-add-btn:hover {
		color: var(--accent-blue);
		background: color-mix(in srgb, var(--accent-blue) 6%, transparent);
	}

	/* ── Computed badge ───────────────────────────────────────────────────── */

	.field-computed-badge {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		padding: var(--space-1) var(--space-3);
		margin: 0 var(--space-3) var(--space-2);
		background: color-mix(in srgb, var(--text-muted) 8%, transparent);
		border-radius: var(--radius-sm);
		font-size: 0.7em;
		font-weight: 600;
		text-transform: uppercase;
		letter-spacing: 0.05em;
		color: var(--text-muted);
		width: fit-content;
	}

	.computed-dot {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: currentColor;
		opacity: 0.7;
	}

	/* ── Advanced section ─────────────────────────────────────────────────── */

	.field-advanced {
		border-top: 1px solid var(--border);
	}

	.advanced-toggle {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		width: 100%;
		padding: var(--space-2) var(--space-3);
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 0.78em;
		font-weight: 500;
		text-transform: uppercase;
		letter-spacing: 0.04em;
		cursor: pointer;
		text-align: left;
	}

	.advanced-toggle:hover {
		color: var(--text-secondary);
		background: color-mix(in srgb, var(--text-muted) 4%, transparent);
	}

	.advanced-chevron {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		transition: transform 0.15s ease;
	}

	.advanced-chevron.open {
		transform: rotate(90deg);
	}

	.advanced-badge {
		margin-left: auto;
		color: var(--accent-blue);
		font-size: 0.9em;
		line-height: 1;
	}

	.advanced-content {
		display: flex;
		flex-direction: column;
		gap: var(--space-2);
		padding: 0 var(--space-3) var(--space-3);
	}

	.advanced-row {
		display: flex;
		align-items: center;
		gap: var(--space-2);
		flex-wrap: wrap;
	}

	.advanced-row--inline {
		cursor: pointer;
	}

	.advanced-label {
		font-size: 0.78em;
		font-weight: 500;
		color: var(--text-secondary);
		min-width: 90px;
	}

	.advanced-hint {
		font-size: 0.72em;
		color: var(--text-muted);
	}

	.advanced-hint--alone {
		flex: 1;
		font-style: italic;
	}

	.advanced-input {
		flex: 1;
		min-width: 140px;
		padding: var(--space-1) var(--space-2);
		background: var(--bg-secondary);
		border: 1px solid transparent;
		border-radius: var(--radius-sm);
		font-size: 0.85em;
		color: var(--text-primary);
	}

	.advanced-input--short {
		flex: 0 0 auto;
		width: 90px;
		min-width: 90px;
	}

	.advanced-input:hover:not(:disabled) {
		border-color: var(--border);
	}

	.advanced-input:focus {
		border-color: var(--accent-blue);
	}

	.advanced-input:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}

	.advanced-inline-check {
		display: inline-flex;
		align-items: center;
		gap: var(--space-2);
		font-size: 0.85em;
		color: var(--text-primary);
		cursor: pointer;
	}

	.advanced-inline-check input[type='checkbox']:disabled + span {
		opacity: 0.5;
	}

	.advanced-clear {
		background: none;
		border: none;
		color: var(--text-muted);
		font-size: 0.78em;
		text-decoration: underline;
		cursor: pointer;
		padding: 0 var(--space-1);
	}

	.advanced-clear:hover:not(:disabled) {
		color: var(--accent-red);
	}

	.advanced-clear:disabled {
		opacity: 0.5;
		cursor: not-allowed;
	}
</style>
