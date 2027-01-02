<script lang="ts">
	import { page } from '$app/state';
	import Alerts from '#lib/Alerts.svelte';
	import { answers, app } from '#lib/app.svelte.ts';
	import Banner from '#lib/Banner.svelte';
	import Head from '#lib/Head.svelte';
	import { phone } from '#lib/phone.ts';

	let { children } = $props();
	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const up = $derived(!!s && answers(s));
	const base = $derived(`/servers/${page.params.id}/game`);
	const pages = $derived([
		[base, 'Queues'],
		[`${base}/arcade`, 'Arcade'],
		[`${base}/season`, 'Season'],
		[`${base}/rewards`, 'Rewards'],
		[`${base}/changes`, 'Changes'],
		[`${base}/advanced`, 'Advanced']
	]);
	const at = $derived(page.url.pathname.replace(/\/$/, ''));
</script>

{#if s}
	<Head title="Game" trail={[{ name: 'Servers', href: '/' }, { name: s.label, href: `/servers/${s.id}` }]} />
{:else}
	<Head title="No such server" trail={[{ name: 'Servers', href: '/' }]} />
{/if}
{#if !app.admin}
	<p class="panel reading">Only an admin can see the game's rules.</p>
{:else if s}
	{#if phone.current}<p>Of {s.label} alone</p>{/if}
	<nav class="chips" aria-label="The game's rules">
		{#each pages as [href, name] (href)}<a class="chip" {href} aria-current={at === href ? 'page' : undefined}>{name}</a>{/each}
	</nav>
	{#if !up}<Alerts server={s} />
	{:else if s.game}
		{@render children()}
	{:else}
		<Banner tone="info" title="{s.label} needs agent 0.4.0">This server's agent is from before this page. Everything here works once the server has a new machine with the newer agent.</Banner>
	{/if}
{/if}

<style>
	.chip[aria-current] {
		background: var(--aw-tint);
		border-color: transparent;
		box-shadow: inset 0 0 0 2px var(--aw-magenta);
		color: var(--aw-bright);
		font-weight: 600;
	}
</style>
