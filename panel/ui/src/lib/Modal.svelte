<script lang="ts">
	import type { Snippet } from 'svelte';

	interface Props {
		title: string;
		danger?: boolean;
		kind?: 'dialog' | 'drawer' | 'sheet' | 'wide';
		close: () => void;
		children: Snippet;
	}
	let { title, danger = false, kind = 'dialog', close, children }: Props = $props();
	const id = $props.id();

	/** showModal keeps the focus inside, closes on Escape, and gives the focus back at the end. */
	function open(el: HTMLDialogElement) {
		const before = document.activeElement;
		el.showModal();
		return () => {
			el.close();
			if (before instanceof HTMLElement && before.isConnected) before.focus();
		};
	}
</script>

<dialog
	class={[kind, { danger }]}
	aria-labelledby={id}
	{@attach open}
	oncancel={(e) => {
		e.preventDefault();
		close();
	}}
	onclick={(e) => {
		if (e.target === e.currentTarget) close();
	}}
>
	<div class="inside">
		<h2 class={{ page: kind === 'drawer' }} {id}>{title}</h2>
		{@render children()}
	</div>
</dialog>

<style>
	dialog {
		width: 500px;
		max-width: calc(100vw - 32px);
		max-height: calc(100dvh - 32px);
		margin: auto;
		padding: 0;
		overflow: auto;
		overscroll-behavior: contain;
		border: 1px solid var(--aw-hair);
		border-radius: var(--aw-radius-card);
		background: var(--aw-glass-solid);
		color: var(--aw-fg);
		box-shadow: var(--aw-shadow-dialog);
		animation: rise var(--aw-base) var(--aw-ease-out);
	}
	dialog.danger {
		border-color: var(--aw-err);
	}
	dialog::backdrop {
		background: var(--aw-scrim);
	}
	.inside {
		display: flex;
		flex-direction: column;
		gap: 20px;
		padding: 24px;
	}
	h2 {
		overflow-wrap: anywhere;
	}
	h2.page {
		font: var(--aw-text-page);
		letter-spacing: -0.02em;
		padding-right: 90px;
	}
	.drawer {
		width: 420px;
		height: calc(100dvh - 40px);
		max-height: none;
		margin: 20px 20px 20px auto;
		animation-name: slide;
	}
	.drawer .inside {
		min-height: 100%;
		gap: 18px;
	}
	.wide {
		width: 900px;
	}
	.sheet {
		width: 100%;
		max-width: none;
		margin: auto 0 0;
		border-radius: var(--aw-radius-card) var(--aw-radius-card) 0 0;
		animation-name: slide-up;
	}
	.sheet .inside {
		gap: 12px;
		padding: 24px 20px calc(24px + env(safe-area-inset-bottom));
	}
	@keyframes rise {
		from {
			opacity: 0;
			transform: translateY(8px);
		}
	}
	@keyframes slide {
		from {
			transform: translateX(40px);
			opacity: 0;
		}
	}
	@keyframes slide-up {
		from {
			transform: translateY(60px);
			opacity: 0;
		}
	}
	@media (max-width: 999px) {
		.drawer {
			width: calc(100vw - 32px);
			height: auto;
			max-height: calc(100dvh - 32px);
			margin: auto;
		}
	}
</style>
