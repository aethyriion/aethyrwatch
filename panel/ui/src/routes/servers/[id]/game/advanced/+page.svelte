<script lang="ts">
	import { page } from '$app/state';
	import { app } from '#lib/app.svelte.ts';
	import Banner from '#lib/Banner.svelte';
	import { load } from '#lib/load.svelte.ts';
	import { clearSignIns, everybody, toggle } from '#lib/questions.ts';
	import type { Toggle } from '#lib/types.ts';

	/** The server's own switches, and what overwrites something of every account. */
	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const read = load<{ switches: Toggle[] }>(() => (s ? `/api/servers/${s.id}/switches` : null));
	const all = $derived(read.value?.switches ?? []);
	const spoils = $derived(all.filter((t) => t.test && t.now));
	let level = $state<number | null>(null);
	let sr = $state<number | null>(null);
	let queue = $state('all');
</script>

{#if s}
	{#if read.error}<p class="help error" role="alert">{read.error}</p>{/if}
	{#if spoils.length}<Banner tone="warning" title="A test is on">{spoils.map((t) => t.title).join(', ')}. This spoils real matches on {s.label}.</Banner>{/if}
	<section class="panel" aria-labelledby="switches">
		<h2 id="switches">Switches</h2>
		{#each all as t (t.name)}
			<div class="switch">
				<div>
					<h3 id={t.name}>{t.title}</h3>
					<p class="help">{t.text}{t.test ? ' For tests only.' : ''}</p>
				</div>
				<div class="chips" role="group" aria-labelledby={t.name}>
					{#each t.choices as c (c.value)}<button class="chip" aria-pressed={t.now === c.value} onclick={() => t.now !== c.value && toggle(s, t, c)}>{c.text[0].toUpperCase() + c.text.slice(1)}</button>{/each}
				</div>
			</div>
		{:else}{#if !read.error}<p>Loading…</p>{/if}{/each}
	</section>
	<section class="panel" aria-labelledby="every">
		<h2 id="every">Every account</h2>
		<p class="help">This overwrites what every player has, and there is no undo. The panel makes a backup first.</p>
		<form
			onsubmit={(e) => {
				e.preventDefault();
				everybody(s, 'level-all', `Set level ${level}`, { level }, () => (level = null));
			}}
		>
			<div>
				<label class="label" for="level">Level of everybody</label>
				<input id="level" class="field" type="number" min="1" max="9999" required bind:value={level} />
			</div>
			<button class="button danger" disabled={!level || !!s.operation}>Set every level</button>
		</form>
		<form
			onsubmit={(e) => {
				e.preventDefault();
				everybody(s, 'rank-all', `Set ${sr} SR`, { queue, sr }, () => (sr = null));
			}}
		>
			<div>
				<label class="label" for="queue">Rank in</label>
				<select id="queue" class="field" bind:value={queue}><option value="all">Every queue</option><option value="tank">Tank</option><option value="damage">Damage</option><option value="support">Support</option><option value="open">Open queue</option></select>
			</div>
			<div>
				<label class="label" for="sr">SR of everybody</label>
				<input id="sr" class="field" type="number" min="1" max="5000" required bind:value={sr} />
			</div>
			<button class="button danger" disabled={!sr || !!s.operation}>Set every rank</button>
		</form>
	</section>
	<section class="panel" aria-labelledby="signins">
		<h2 id="signins">Sign-ins</h2>
		<p class="help">The server remembers a limited number of sign-ins. Clear old ones when it refuses new players.</p>
		<button class="button self" onclick={() => clearSignIns(s)}>Clear old sign-ins</button>
	</section>
{/if}

<style>
	section {
		display: grid;
		gap: 18px;
		padding: 20px;
	}
	.switch {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 14px 24px;
		padding-top: 16px;
		border-top: 1px solid var(--aw-hair);
	}
	.switch .chips {
		flex-shrink: 0;
	}
	h3 {
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.help {
		margin: 4px 0 0;
	}
	form {
		display: flex;
		align-items: end;
		gap: 14px;
	}
	form > div {
		flex: 1;
		min-width: 0;
	}
	form .button {
		min-height: 46px;
	}
	.self {
		justify-self: start;
	}
	select option {
		background: var(--aw-glass-solid);
		color: var(--aw-bright);
	}
	@media (max-width: 999px) {
		.switch,
		form {
			flex-direction: column;
			align-items: stretch;
		}
		.switch .chips {
			flex-wrap: wrap;
		}
	}
</style>
