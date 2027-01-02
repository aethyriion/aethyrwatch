<script lang="ts">
	import type { Snippet } from 'svelte';
	import mark from '#lib/art/mark.svg';
	import { app } from '#lib/app.svelte.ts';

	interface Props {
		title: string;
		trail?: { name: string; href: string }[];
		/** The page is about one server: with several, it lets the person choose. */
		choose?: boolean;
		badge?: Snippet;
		children?: Snippet;
	}
	let { title, trail = [], choose = false, badge, children }: Props = $props();
</script>

<svelte:head><title>{title} · AethyrWatch</title></svelte:head>

<div class="head">
	<img src={mark} alt="" />
	{#if trail.length}
		<nav aria-label="Where this page is">
			{#each trail as t (t.href)}<a href={t.href}>{t.name}</a> /{' '}{/each}
		</nav>
	{/if}
	<h1>{title}</h1>
	{@render badge?.()}
	{#if children}<div class="row push">{@render children()}</div>{/if}
</div>
{#if choose && app.servers && app.servers.length > 1}
	<div class="chips" role="group" aria-label="Server">
		{#each app.servers as s (s.id)}
			<button class="chip" aria-pressed={app.server?.id === s.id} onclick={() => (app.chosen = s.id)}>{s.label}</button>
		{/each}
	</div>
{/if}

<style>
	.head {
		display: flex;
		flex-wrap: wrap; /* the buttons go below when a window is narrow or a name long */
		align-items: center;
		gap: 10px 14px;
		min-height: 52px;
	}
	img {
		display: none;
	}
	nav {
		white-space: nowrap;
	}
	nav a {
		border-radius: 4px;
	}
	nav a:hover {
		color: var(--aw-bright);
		text-decoration: underline;
	}
	h1 {
		white-space: nowrap;
	}
	@media (max-width: 999px) {
		.head {
			flex-wrap: nowrap;
			min-height: 44px;
			gap: 12px;
			justify-content: flex-start;
		}
		.head :global(.badge) {
			margin-left: auto;
		}
		.head :global(.badge ~ .push) {
			margin-left: 0;
		}
		img {
			display: block;
			width: 30px;
			height: 30px;
		}
		nav {
			display: none;
		}
	}
</style>
