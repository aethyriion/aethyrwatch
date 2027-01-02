<script lang="ts">
	import { page } from '$app/state';
	import { app } from '#lib/app.svelte.ts';
	import { count, date } from '#lib/format.ts';
	import { load } from '#lib/load.svelte.ts';
	import { phone } from '#lib/phone.ts';
	import { endCode } from '#lib/questions.ts';
	import type { RewardCode, Rewards } from '#lib/types.ts';

	const s = $derived(app.servers?.find((v) => v.id === page.params.id));
	const id = $derived(s?.id);
	const rewards = load<Rewards>(() => id && `/api/servers/${id}/rewards`);
	const now = $derived(rewards.value);

	const empty = { code: '', label: '', uses: 0, per_account: 1, until: '', credits: 0, comp_points: 0, league_tokens: 0, boxes: 0, box_type: 0 };
	let made = $state({ ...empty });
	let busy = $state(false);
	let error = $state('');
	$effect(() => {
		void id;
		made = { ...empty };
		error = '';
	});

	async function send(action: string, body: unknown, title: string, text: string) {
		busy = true;
		error = '';
		try {
			const ok = await app.act(s!, action, body, 'the rewards were being changed. It may have worked');
			if (ok) app.toast('good', title, text);
			return !!ok;
		} catch (e) {
			error = (e as Error).message;
			return false;
		} finally {
			busy = false;
		}
	}
	async function create() {
		const code = made.code.trim().toUpperCase();
		if (await send('reward-create', { ...made, code }, `${code} is ready`, `Players type .redeem ${code} in the chat.`)) made = { ...empty };
	}
	function gives(c: RewardCode): string {
		const g = c.grants;
		return [
			g.credits && count(g.credits, 'credit'),
			g.comp_points && count(g.comp_points, 'competitive point'),
			g.league_tokens && count(g.league_tokens, 'league token'),
			...Object.entries(g.boxes ?? {}).map(([type, n]) => `${n} × ${type} box`),
			g.items?.length && count(g.items.length, 'item')
		]
			.filter(Boolean)
			.join(', ');
	}
	const states = { active: 'Works', expired: 'Out of time', exhausted: 'Used up', revoked: 'Ended' };
	const numbers = [
		['credits', 'Credits', 2147483647],
		['comp_points', 'Competitive points', 2147483647],
		['league_tokens', 'League tokens', 2147483647],
		['boxes', 'Loot boxes', 1000]
	] as const;
</script>

{#if rewards.error}<p class="help error" role="alert">{rewards.error}</p>{:else if !now}<p role="status">Loading…</p>{/if}
{#if s && now}
	{#if error}<p class="help error" role="alert">{error}</p>{/if}
	<div class="columns">
		<section class="panel" aria-labelledby="xp">
			<h2 id="xp">XP from matches</h2>
			<div class="chips" role="group" aria-labelledby="xp">
				{#each [1, 1.5, 2, 3, 5] as n (n)}
					<button class="chip" aria-pressed={now.economy.xp_multiplier === n} disabled={busy} onclick={() => now.economy.xp_multiplier !== n && send('economy', { xp: n }, `XP is ${n} times the usual`, 'It counts from now on.')}>{n === 1 ? 'Usual' : `${n} ×`}</button>
				{/each}
			</div>
			<p class="small">{[1, 1.5, 2, 3, 5].includes(now.economy.xp_multiplier) ? '' : `Now ${now.economy.xp_multiplier} times the usual. `}Above the usual, players are told that it is happy hour. A restart sets it back.</p>
		</section>
		<section class="panel" aria-labelledby="refill">
			<h2 id="refill">Loot boxes</h2>
			<div class="chips" role="group" aria-labelledby="refill">
				{#each [['sandbox', 'Always refilled'], ['progression', 'Only earned']] as [mode, label] (mode)}
					<button class="chip" aria-pressed={now.economy.mode === mode} disabled={busy} onclick={() => now.economy.mode !== mode && send('economy', { value: mode }, `Loot boxes: ${label.toLowerCase()}`, 'It counts from now on.')}>{label}</button>
				{/each}
			</div>
			<p class="small">Always refilled: whoever runs low gets new boxes by themselves. A restart sets it back.</p>
		</section>
	</div>
	<section class="panel" aria-labelledby="new">
		<h2 id="new">New reward code</h2>
		<form
			onsubmit={(e) => {
				e.preventDefault();
				create();
			}}
		>
			<div class="two"><label class="label" for="code">Code</label><input id="code" class="field" required minlength="3" maxlength="64" pattern="[A-Za-z0-9][A-Za-z0-9\-]*" autocomplete="off" bind:value={made.code} /></div>
			<div class="two"><label class="label" for="label">Note, for staff only</label><input id="label" class="field" maxlength="100" autocomplete="off" bind:value={made.label} /></div>
			{#each numbers as [key, label, most] (key)}
				<div><label class="label" for={key}>{label}</label><input id={key} class="field" type="number" min="0" max={most} required bind:value={made[key]} /></div>
			{/each}
			{#if made.boxes > 0}
				<div><label class="label" for="type">Kind of box</label><select id="type" class="field" bind:value={made.box_type}>{#each now.box_types as b (b.id)}<option value={b.id}>{b.name}</option>{/each}</select></div>
			{/if}
			<div><label class="label" for="uses">Uses, 0 for no limit</label><input id="uses" class="field" type="number" min="0" max="1000000" required bind:value={made.uses} /></div>
			<div><label class="label" for="each">Uses per player</label><input id="each" class="field" type="number" min="1" max="1000" required bind:value={made.per_account} /></div>
			<div>
				<label class="label" for="until">Works for</label>
				<select id="until" class="field" bind:value={made.until}>{#each [['', 'No end'], ['1d', '1 day'], ['7d', '7 days'], ['30d', '30 days'], ['365d', '1 year']] as [v, label] (v)}<option value={v}>{label}</option>{/each}</select>
			</div>
			<button class={['button outline', { wide: phone.current }]} disabled={busy}>Make the code</button>
		</form>
		<p class="small">Players type <b>.redeem {made.code.trim().toUpperCase() || 'CODE'}</b> in the lobby chat. A code cannot be changed later, only ended.</p>
	</section>
	<section class="panel" aria-labelledby="codes">
		<h2 id="codes">Reward codes</h2>
		<ul>
			{#each now.codes ?? [] as c (c.code)}
				<li>
					<div class="what">
						<b>{c.code}</b>
						<p>{gives(c)}{c.label ? `. ${c.label}` : ''}</p>
						<p>{states[c.status] ?? c.status}, used {c.uses}{c.max_uses ? ` of ${c.max_uses}` : ''} times{c.expires_at ? `, until ${date(c.expires_at)}` : ''}</p>
					</div>
					{#if c.status === 'active'}<button class="button little danger" onclick={() => endCode(s, c)}>End<span class="sr"> {c.code}</span></button>{/if}
				</li>
			{:else}<li>There is no code yet</li>{/each}
		</ul>
	</section>
{/if}

<style>
	.columns {
		display: grid;
		grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
		gap: 14px;
	}
	.panel {
		display: flex;
		flex-direction: column;
		gap: 16px;
	}
	form {
		display: grid;
		grid-template-columns: repeat(4, minmax(0, 1fr));
		align-items: end;
		gap: 16px 12px;
	}
	.two {
		grid-column: span 2;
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
	.what {
		min-width: 0;
		overflow-wrap: anywhere;
	}
	.what b {
		color: var(--aw-bright);
	}
	.what p {
		font: var(--aw-text-small);
	}
	select option {
		background: var(--aw-raise);
	}
	@media (max-width: 999px) {
		.columns {
			grid-template-columns: minmax(0, 1fr);
		}
		form {
			grid-template-columns: repeat(2, minmax(0, 1fr));
		}
		form .wide {
			grid-column: 1 / -1;
		}
	}
</style>
