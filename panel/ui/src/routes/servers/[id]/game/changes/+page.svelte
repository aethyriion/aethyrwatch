<script lang="ts">
	import { page } from '$app/state';
	import { app } from '#lib/app.svelte.ts';
	import { count } from '#lib/format.ts';
	import { load } from '#lib/load.svelte.ts';
	import type { Changes } from '#lib/types.ts';

	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const id = $derived(s?.id);
	const changes = load<Changes>(() => id && `/api/servers/${id}/changes`);
	const now = $derived(changes.value);

	const list = $derived.by(() => {
		if (!now) return [];
		const rows: { what: string; is: string; href: string }[] = [];
		if (now.players_to_start) rows.push({ what: 'Players who start a match', is: String(now.players_to_start), href: `/servers/${id}/game` });
		if (now.forced_map) rows.push({ what: 'One map everywhere', is: now.forced_map.name, href: `/servers/${id}/game` });
		for (const c of now.cards ?? []) {
			const own = [c.players_to_start && `starts with ${count(c.players_to_start, 'player')}`, c.fill_running && 'joins running matches', c.pairs_changed && 'other maps'].filter(Boolean);
			rows.push({ what: `Queue ${c.name || 'without a name'}`, is: own.join(', '), href: `/servers/${id}/game` });
		}
		for (const a of now.arcade ?? []) rows.push({ what: `Arcade slot ${a.slot}`, is: a.name || 'empty', href: `/servers/${id}/game/arcade` });
		if (now.competitive_season) rows.push({ what: 'Competitive season', is: String(now.competitive_season), href: `/servers/${id}/game/season` });
		if (now.login_limit !== null) rows.push({ what: 'Sign-in limit', is: now.login_limit ? String(now.login_limit) : 'none', href: `/servers/${id}/settings` });
		if (now.settings?.length) rows.push({ what: 'Settings', is: now.settings.map((v) => v.name.replace(/^OW174_/, '').toLowerCase().replaceAll('_', ' ')).join(', '), href: `/servers/${id}/settings` });
		return rows;
	});
</script>

{#if changes.error}<p class="help error" role="alert">{changes.error}</p>{:else if !now}<p role="status">Loading…</p>{/if}
{#if now}
	<section class="panel" aria-labelledby="changes">
		<h2 id="changes">What differs from a fresh server</h2>
		<ul>
			{#each list as row, i (i)}
				<li><div><b>{row.what}</b><p>{row.is}</p></div><a class="button little" href={row.href}>Open<span class="sr"> {row.what}</span></a></li>
			{:else}<li>Nothing</li>{/each}
		</ul>
		<p class="small">All of this stays after a restart. XP and loot boxes are not here, because a restart sets them back.</p>
	</section>
{/if}

<style>
	.panel {
		display: flex;
		flex-direction: column;
		gap: 12px;
	}
	li {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 12px 0;
	}
	li + li {
		border-top: 1px solid var(--aw-hair);
	}
	li b {
		color: var(--aw-bright);
	}
	li p {
		font: var(--aw-text-small);
		overflow-wrap: anywhere;
	}
</style>
