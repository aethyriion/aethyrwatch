<script lang="ts">
	import { answers, groups } from '#lib/app.svelte.ts';
	import { arc, parts, point } from '#lib/dial.ts';
	import { clock } from '#lib/format.ts';
	import type { Server } from '#lib/types.ts';

	let { server }: { server: Server } = $props();
	const known = $derived(answers(server));
	const g = $derived(groups(server));
	const dial = $derived(known ? parts(g.match, g.queue, g.menu, server.limit) : parts(0, 0, 0, Math.min(server.limit || 60, 64)));
	const light = $derived(point(dial.end, 155.5));
	const places = $derived(server.limit ? `of ${server.limit} places` : 'no limit');
	const text = $derived(
		known
			? `${g.total} players, ${places}` + (g.known ? `: ${g.match} in a match, ${g.queue} searching, ${g.menu} in the menu` : '')
			: `Not known now. ${server.players} players at ${clock(server.seen_at)}`
	);
</script>

<div class="dial" role="img" aria-label={text}>
	<svg viewBox="-160 -160 320 320" aria-hidden="true">
		<circle r="155.5" class="orbit" />
		{#each dial.parts as p, i (i)}<path d={arc(p.from, p.to, 131)} class={p.kind} />{/each}
		{#if known && server.state === 'live' && g.total > 0}<circle cx={light[0]} cy={light[1]} r="7" class="light" />{/if}
	</svg>
	<div class="middle" aria-hidden="true">
		<b class={{ unknown: !known }}>{known ? g.total : '?'}</b>
		<span>{known ? places : `was ${server.players} at ${clock(server.seen_at)}`}</span>
	</div>
</div>

<style>
	.dial {
		position: relative;
		width: 320px;
		max-width: 100%;
		aspect-ratio: 1;
		margin: 0 auto;
	}
	svg {
		display: block;
		width: 100%;
		height: 100%;
	}
	path {
		fill: none;
		stroke-width: 18;
	}
	.orbit {
		fill: none;
		stroke: var(--aw-hair);
	}
	.match {
		stroke: var(--aw-magenta);
	}
	.queue {
		stroke: var(--aw-bright);
	}
	.menu {
		stroke: var(--aw-dim);
	}
	.free {
		stroke: var(--aw-raise);
	}
	.light {
		fill: var(--aw-cyan);
	}
	.middle {
		position: absolute;
		inset: 0;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 2px;
	}
	b {
		font: var(--aw-text-count);
		letter-spacing: -0.04em;
		color: var(--aw-bright);
	}
	b.unknown {
		color: var(--aw-dim);
	}
	span {
		font: var(--aw-text-data);
	}
</style>
