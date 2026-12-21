<script lang="ts">
	import type { Snippet } from 'svelte';
	import type { HTMLButtonAttributes } from 'svelte/elements';

	interface Props extends HTMLButtonAttributes {
		/** primary = filled violet (AA text via --accent-primary-strong);
		 *  secondary = raised neutral; ghost = borderless; danger = red tint
		 *  (entry-level destructive); danger-solid = filled red for the FINAL
		 *  confirm of an irreversible action (AA white text via
		 *  --accent-red-strong). */
		variant?: 'primary' | 'secondary' | 'ghost' | 'danger' | 'danger-solid';
		size?: 'sm' | 'md';
		/** At least 44x44 and 14px text on a phone or a coarse pointer (a touch target). */
		touch?: boolean;
		/** The rendered <button>, for a caller that needs the node (focus, contains). */
		element?: HTMLButtonElement;
		children: Snippet;
	}

	let {
		variant = 'secondary',
		size = 'md',
		touch = false,
		element = $bindable(),
		type = 'button',
		class: className = '',
		children,
		...rest
	}: Props = $props();
</script>

<button bind:this={element} {...rest} class="btn {variant} {size} {className}" class:touch {type}>
	{@render children()}
</button>

<style>
	.btn {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		gap: 6px;
		border-radius: var(--radius);
		font-weight: 600;
		font-family: inherit;
		line-height: 1.5;
		white-space: nowrap;
		cursor: pointer;
		border: 1px solid transparent;
		transition: background 0.12s, border-color 0.12s, filter 0.12s;
	}

	.btn.md {
		padding: 6px 14px;
		font-size: calc(13px * var(--text-scale, 1));
	}

	.btn.sm {
		padding: 3px 10px;
		font-size: calc(12px * var(--text-scale, 1));
	}

	@media (max-width: 768px), (pointer: coarse) {
		.btn.touch {
			min-height: 44px;
			min-width: 44px;
			font-size: calc(14px * var(--text-scale, 1));
		}
	}

	.btn:disabled {
		opacity: 0.5;
		cursor: default;
		pointer-events: none;
	}

	.btn:focus-visible {
		outline: 2px solid color-mix(in srgb, var(--accent-primary) 65%, transparent);
		outline-offset: 2px;
	}

	.primary {
		background: var(--accent-primary-strong, var(--accent-primary));
		color: var(--text-on-accent);
	}

	.primary:hover:not(:disabled) {
		filter: brightness(1.08);
	}

	.secondary {
		background: var(--bg-tertiary);
		border-color: var(--border);
		color: var(--text-primary);
	}

	.secondary:hover:not(:disabled) {
		border-color: var(--border-strong);
		background: var(--bg-hover);
	}

	.ghost {
		background: none;
		color: var(--text-secondary);
	}

	.ghost:hover:not(:disabled) {
		background: var(--bg-hover);
		color: var(--text-primary);
	}

	.danger {
		background: color-mix(in srgb, var(--accent-red) 12%, transparent);
		border-color: color-mix(in srgb, var(--accent-red) 40%, transparent);
		color: var(--accent-red);
	}

	.danger:hover:not(:disabled) {
		background: color-mix(in srgb, var(--accent-red) 20%, transparent);
		border-color: var(--accent-red);
	}

	.danger-solid {
		background: var(--accent-red-strong, #dc2626);
		color: var(--text-on-accent);
	}

	.danger-solid:hover:not(:disabled) {
		filter: brightness(1.1);
	}
</style>
