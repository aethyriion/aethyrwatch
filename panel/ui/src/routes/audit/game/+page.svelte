<script lang="ts">
	import Alerts from '#lib/Alerts.svelte';
	import { answers, app } from '#lib/app.svelte.ts';
	import Banner from '#lib/Banner.svelte';
	import { stamp } from '#lib/format.ts';
	import Head from '#lib/Head.svelte';
	import { load } from '#lib/load.svelte.ts';

	/** The game server's own audit log: what game admins did in the game, and what the panel asked for. */
	const s = $derived(app.server);
	const up = $derived(!!s && answers(s));
	const log = load<{ total: number; entries: { seq: number; time: string; actor: string; act: string; account: string }[] }>(() => (app.admin && s?.game && up ? `/api/servers/${s.name}/game-audit` : null));
</script>

<Head title="In the game" choose />
{#if !app.admin}
	<p class="panel reading">Only an admin can see the audit log.</p>
{:else if s}
	<p><a href="/audit">The panel’s audit log</a></p>
	{#if !up}<Alerts server={s} />
	{:else if !s.game}
		<Banner tone="info" title="{s.label} needs agent 0.4.0">This works once the server has a new machine with the newer agent.</Banner>
	{:else if log.error}<p class="help error" role="alert">{log.error}</p>
	{:else if log.value}
		<section class="panel" aria-label="The game server’s audit log">
			<p class="help">The last {log.value.entries.length} of {log.value.total} entries. “chat admin” is somebody who typed a command in the game; “admin” is the panel. Values are left out, because some are secret.</p>
			<ul>
				{#each log.value.entries as e (e.seq)}<li><span>{stamp(e.time)}</span><b>{e.act}</b><span>{e.account || '–'}</span><span>{e.actor}</span></li>{/each}
			</ul>
		</section>
	{:else}<p class="panel reading">Loading…</p>{/if}
{/if}

<style>
	section {
		display: grid;
		gap: 14px;
		padding: 20px;
	}
	.help {
		margin: 0;
	}
	li {
		display: grid;
		grid-template-columns: 180px 1fr 1fr 1fr;
		gap: 12px;
		padding: 11px 0;
		border-top: 1px solid var(--aw-hair);
		overflow-wrap: anywhere;
	}
	li b {
		color: var(--aw-bright);
	}
	@media (max-width: 999px) {
		li {
			grid-template-columns: 1fr 1fr;
		}
	}
</style>
