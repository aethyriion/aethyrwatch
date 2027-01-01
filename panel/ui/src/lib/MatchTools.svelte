<script lang="ts">
	import { app } from '#lib/app.svelte.ts';
	import { load } from '#lib/load.svelte.ts';
	import type { Entity, MatchPlayer, Server, Tools } from '#lib/types.ts';

	/** The tools for one running match. Each is for one player, or for a bot that was added for a player. */
	let { server: s, id: match, players }: { server: Server; id: string; players: MatchPlayer[] } = $props();
	const id = $props.id();
	const path = $derived(`/api/servers/${s.name}/matches/${match}/tools`);
	const tools = load<Tools>(() => path);
	const stances = [
		['enemy', 'Enemy'],
		['ally', 'Ally'],
		['ally,follow', 'Ally that follows them'],
		['passive', 'Enemy that only stands'],
		['ally,passive', 'Ally that only stands']
	];
	const buttons = [
		['fire', 'Fire'],
		['second', 'Second fire'],
		['ability1', 'First ability'],
		['ability2', 'Second ability'],
		['ultimate', 'Ultimate'],
		['jump', 'Jump'],
		['crouch', 'Crouch'],
		['melee', 'Melee']
	];

	let chosen = $state('');
	let hero = $state('');
	let to = $state('');
	let point = $state('');
	let seconds = $state(60);
	let stance = $state('enemy');
	let body = $state('');
	let bot = $state('');
	let press = $state('fire');
	let hold = $state(2);
	let joins = $state('');
	let team = $state(1);
	let busy = $state(false);
	let wrong = $state({ part: '', text: '' });

	// Somebody may leave the match while the page is open.
	const who = $derived(players.find((p) => p.account === chosen)?.account ?? players[0].account);
	const bodies = $derived(tools.value?.bodies ?? []);
	const heroes = $derived(bodies.filter((b) => !b.npc));
	const bots = $derived(tools.value?.bots ?? []);
	const b = $derived(bots.find((v) => v.entity === bot) ?? bots[0]);
	const key = (e: Entity) => (e.kind === 'player' ? `player ${e.account}` : e.id);
	const others = $derived((tools.value?.entities ?? []).filter((e) => e.alive));
	const free = $derived((s.player_list ?? []).filter((p) => p.state !== 'match'));
	const named = (v: { guid: string; name: string }) => (bodies.filter((o) => o.name === v.name).length > 1 ? `${v.name} (${v.guid.slice(-3)})` : v.name);

	async function send(part: string, action: string, input: object, title: string) {
		busy = true;
		wrong = { part: '', text: '' };
		try {
			if (await app.act(s, action, input, 'the match was being changed. It may have worked')) app.toast('good', title, '');
		} catch (e) {
			wrong = { part, text: (e as Error).message };
		} finally {
			busy = false;
		}
	}

	/** at is the place that was typed, or where the chosen one stands at this moment. */
	async function at(): Promise<string> {
		if (to === 'point') return point.replace(/\s/g, '');
		const now: Tools = await app.get(path);
		const e = now.entities?.find((v) => key(v) === to);
		if (!e) throw new Error('They are not in the match any more');
		return e.position.map((n) => n.toFixed(2)).join(',');
	}
	async function move(part: string, action: string, input: object, title: string) {
		let place: string;
		try {
			place = await at();
		} catch (e) {
			wrong = { part, text: (e as Error).message };
			return;
		}
		await send(part, action, { ...input, at: place }, title);
	}
	const submit = (run: () => unknown) => (e: SubmitEvent) => {
		e.preventDefault();
		run();
	};
</script>

{#snippet failed(part: string)}{#if wrong.part === part}<p class="help error" role="alert">{wrong.text}</p>{/if}{/snippet}

<section class="panel" aria-labelledby="{id}-p">
	<h2 id="{id}-p">Match tools</h2>
	{#if tools.error}<p class="help error" role="alert">{tools.error}</p>{/if}
	<div class="two">
		<div>
			<label class="label" for="{id}-who">Player</label>
			<select id="{id}-who" class="field" bind:value={() => who, (v) => (chosen = v)}>{#each players as p (p.account)}<option value={p.account}>{p.name}, team {p.team}</option>{/each}</select>
		</div>
		<div>
			<label class="label" for="{id}-to">Place, to move or look to</label>
			<select id="{id}-to" class="field" bind:value={to}>
				<option value="">Choose one</option>
				{#each others as e (e.id)}<option value={key(e)}>Where {e.account} is</option>{/each}
				<option value="point">A point on the map</option>
			</select>
		</div>
		{#if to === 'point'}
			<div>
				<label class="label" for="{id}-point">Point: X, height, Z in metres</label>
				<input id="{id}-point" class="field" placeholder="12.5, 0, -20" bind:value={point} />
			</div>
		{/if}
	</div>
	<div class="row">
		<button class="button" disabled={busy} onclick={() => send('player', 'player-heal', { name: who, percent: 100 }, `${who} is healed`)}>Heal</button>
		<button class="button" disabled={busy} onclick={() => send('player', 'player-cooldowns', { name: who }, `The cooldowns of ${who} are reset`)}>Reset cooldowns</button>
		<button class="button" disabled={busy} onclick={() => send('player', 'player-ult', { name: who, percent: 100 }, `The ultimate of ${who} is ready`)}>Fill ultimate</button>
		<button class="button" disabled={busy || !to} onclick={() => move('player', 'player-move', { name: who }, `${who} is moved`)}>Move them there</button>
		<button class="button" disabled={busy || !to} onclick={() => move('player', 'player-face', { name: who }, `${who} looks there`)}>Turn their view there</button>
	</div>
	<form class="line" onsubmit={submit(() => send('player', 'player-hero', { name: who, hero }, `${who} has another hero`))}>
		<div>
			<label class="label" for="{id}-hero">Other hero</label>
			<select id="{id}-hero" class="field" required bind:value={hero}><option value="">Choose one</option>{#each heroes as h (h.guid)}<option value={h.guid}>{h.name}</option>{/each}</select>
		</div>
		<button class="button" disabled={busy || !hero}>Change hero</button>
	</form>
	{@render failed('player')}
</section>

<section class="panel" aria-labelledby="{id}-b">
	<h2 id="{id}-b">Bots</h2>
	<form class="line" onsubmit={submit(() => send('bots', 'bot-add', { name: who, hero: body, value: stance }, 'A bot is added'))}>
		<div>
			<label class="label" for="{id}-body">New bot next to {who}</label>
			<select id="{id}-body" class="field" required bind:value={body}><option value="">Choose one</option>{#each bodies as v (v.guid)}<option value={v.guid}>{named(v)}</option>{/each}</select>
		</div>
		<div>
			<label class="label" for="{id}-stance">It is their</label>
			<select id="{id}-stance" class="field" bind:value={stance}>{#each stances as [value, label] (value)}<option {value}>{label}</option>{/each}</select>
		</div>
		<button class="button" disabled={busy || !body}>Add bot</button>
	</form>
	<p class="help">A match takes at most 8 bots.</p>
	{#if b}
		<div class="two">
			<div>
				<label class="label" for="{id}-bot">Bot</label>
				<select id="{id}-bot" class="field" bind:value={() => b.entity, (v) => (bot = v)}>{#each bots as v (v.entity)}<option value={v.entity}>{v.name}, {v.hero}, of {v.account}</option>{/each}</select>
			</div>
		</div>
		<div class="row">
			<button class="button" disabled={busy} onclick={() => send('bots', 'bot-change', { name: b.account, bot: b.entity, kind: 'heal', percent: 100 }, `${b.name} is healed`)}>Heal bot</button>
			<button class="button" disabled={busy} onclick={() => send('bots', 'bot-change', { name: b.account, bot: b.entity, kind: 'hurt', percent: 50 }, `${b.name} has half its health`)}>Hurt to half</button>
			<button class="button" disabled={busy} onclick={() => send('bots', 'bot-change', { name: b.account, bot: b.entity, kind: 'hurt', percent: 0 }, `${b.name} is dead`)}>Kill bot</button>
			<button class="button" disabled={busy} onclick={() => send('bots', 'bot-change', { name: b.account, bot: b.entity, kind: 'ult', percent: 100 }, `The ultimate of ${b.name} is ready`)}>Fill its ultimate</button>
			<button class="button" disabled={busy || !to} title={to ? undefined : 'Choose a place above first'} onclick={() => move('bots', 'bot-move', { name: b.account, bot: b.entity }, `${b.name} is moved`)}>Move bot to the place above</button>
			<button class="button danger" disabled={busy} onclick={() => send('bots', 'bots-remove', { name: b.account }, `The bots of ${b.account} are gone`)}>Remove all bots of {b.account}</button>
		</div>
		<form class="line" onsubmit={submit(() => send('bots', 'bot-press', { name: b.account, bot: b.entity, kind: press, seconds: hold }, `${b.name} does it`))}>
			<div>
				<label class="label" for="{id}-press">Make it use</label>
				<select id="{id}-press" class="field" bind:value={press}>{#each buttons as [value, label] (value)}<option {value}>{label}</option>{/each}</select>
			</div>
			<div>
				<label class="label" for="{id}-hold">For seconds</label>
				<input id="{id}-hold" class="field" type="number" min="1" max="50" required bind:value={hold} />
			</div>
			<button class="button" disabled={busy}>Do it</button>
		</form>
	{/if}
	{@render failed('bots')}
</section>

<section class="panel" aria-labelledby="{id}-m">
	<h2 id="{id}-m">The match</h2>
	<form class="line" onsubmit={submit(() => send('match', 'time-left', { name: who, seconds }, 'The time left is set'))}>
		<div>
			<label class="label" for="{id}-left">Seconds left in this phase</label>
			<input id="{id}-left" class="field" type="number" min="1" max="3600" required bind:value={seconds} />
		</div>
		<button class="button" disabled={busy}>Set time</button>
	</form>
	<form class="line" onsubmit={submit(() => send('match', 'join-match', { name: joins, to: who, team }, `${joins} joins the match`))}>
		<div>
			<label class="label" for="{id}-joins">Put a player in</label>
			<select id="{id}-joins" class="field" required bind:value={joins}><option value="">Choose one</option>{#each free as p (p.account)}<option value={p.account}>{p.name}</option>{/each}</select>
		</div>
		<div>
			<label class="label" for="{id}-team">On team</label>
			<select id="{id}-team" class="field" bind:value={team}><option value={1}>1</option><option value={2}>2</option></select>
		</div>
		<button class="button" disabled={busy || !joins}>Put in</button>
	</form>
	{@render failed('match')}
</section>

<style>
	section {
		display: grid;
		gap: 18px;
		padding: 20px;
	}
	.two {
		display: grid;
		grid-template-columns: 1fr 1fr;
		gap: 14px;
	}
	.row {
		flex-wrap: wrap;
	}
	.line {
		display: flex;
		align-items: end;
		gap: 14px;
	}
	.line > div {
		flex: 1;
		min-width: 0;
	}
	.line .button {
		min-height: 46px;
	}
	.help {
		margin: 0;
	}
	select option {
		background: var(--aw-glass-solid);
		color: var(--aw-bright);
	}
	@media (max-width: 999px) {
		.two {
			grid-template-columns: 1fr;
		}
		.line {
			flex-direction: column;
			align-items: stretch;
		}
	}
</style>
