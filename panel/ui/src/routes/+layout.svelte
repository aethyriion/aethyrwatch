<script lang="ts">
	import '../app.css';
	import { onMount } from 'svelte';
	import { page } from '$app/state';
	import { answers, app } from '#lib/app.svelte.ts';
	import Ask from '#lib/Ask.svelte';
	import Banner from '#lib/Banner.svelte';
	import mark from '#lib/art/mark.svg';
	import UpdateDialog from '#lib/UpdateDialog.svelte';

	let { children } = $props();
	onMount(() => app.start());

	const path = $derived(page.url.pathname);
	const updating = $derived(app.servers?.find((s) => s.name === app.updating));

	/** total adds up a count of all servers. One that does not answer makes it unknown. */
	function total(of: 'players' | 'matches'): string {
		const list = app.servers ?? [];
		return list.length > 0 && !list.some(answers) ? '?' : String(list.filter(answers).reduce((n, s) => n + s[of], 0));
	}
	function accounts(): string {
		const known = (app.servers ?? []).filter((s) => s.accounts !== null);
		return known.length ? String(known.reduce((n, s) => n + s.accounts!, 0)) : '';
	}
	const items = $derived([
		{ href: '/', name: 'Servers', count: String(app.servers?.length ?? ''), on: path === '/' || path.startsWith('/servers') },
		{ href: '/players', name: 'Players', count: total('players'), on: path === '/players' },
		{ href: '/matches', name: 'Matches', count: total('matches'), on: path === '/matches' },
		{ href: '/accounts', name: 'Accounts', count: accounts(), on: path === '/accounts' }
	]);
	const more = $derived([
		{ href: '/game', name: 'Game', on: path.startsWith('/game') },
		{ href: '/settings', name: 'Settings', on: path === '/settings' },
		{ href: '/audit', name: 'Audit log', on: path === '/audit' }
	]);
</script>

<div class="glow" aria-hidden="true"></div>
{#if app.me && app.servers}
	<a class="skip" href="#main">Skip to the page</a>
	<div class="frame">
		<header class="rail">
			<a href="/" class="lockup"><img src={mark} alt="" />AethyrWatch</a>
			<nav aria-label="Pages">
				{#each items as item (item.href)}
					<a href={item.href} aria-current={item.on ? 'page' : undefined}>{item.name}<span class="count">{item.count}</span></a>
				{/each}
				{#if app.admin}
					{#each more as item (item.href)}<a href={item.href} aria-current={item.on ? 'page' : undefined}>{item.name}</a>{/each}
				{/if}
			</nav>
			<div class="who">
				<span class="face" aria-hidden="true">{app.me.name[0].toUpperCase()}</span>
				<span class="name"><b>{app.me.name}</b>{app.admin ? 'Admin' : 'Moderator'}</span>
				<button onclick={() => app.signOut()}>Sign out</button>
			</div>
		</header>
		<main id="main" class="stack" tabindex="-1">
			{#if !app.connected}
				<Banner tone="warning" title="The panel does not answer">What you see is from before. This page goes on by itself when the connection is back.</Banner>
			{/if}
			{#if app.lost}
				<Banner tone="warning" title="The result is not known">
					The connection broke while {app.lost.what}. {app.lost.look}
					{#snippet action()}<button class="button little" onclick={() => (app.lost = null)}>Close</button>{/snippet}
				</Banner>
			{/if}
			{@render children()}
		</main>
		<nav class="tabs" aria-label="Pages">
			{#each items as item (item.href)}<a href={item.href} aria-current={item.on ? 'page' : undefined}>{item.name}</a>{/each}
			<a href="/more" aria-current={path === '/more' || more.some((m) => m.on) ? 'page' : undefined}>{app.admin ? 'More' : 'Me'}</a>
		</nav>
	</div>
	{#if updating}<UpdateDialog server={updating} />{/if}
	{#key app.question}
		{#if app.question}<Ask question={app.question} />{/if}
	{/key}
{:else}
	<p class="wait" role="status">Loading…</p>
{/if}

<div class="toasts" role="status">
	{#each app.toasts as t (t.id)}
		<div class="toast {t.tone}">
			<div><b>{t.title}</b><p class="small">{t.text}</p></div>
			<button onclick={() => app.drop(t.id)} aria-label="Close this message">×</button>
		</div>
	{/each}
</div>

<style>
	.glow {
		position: fixed;
		inset: 0;
		z-index: -1;
		pointer-events: none;
		background:
			url('#lib/art/orbits.svg') top center / 1440px 900px no-repeat,
			url('#lib/art/glow.svg') calc(50% + 280px) -120px / 1280px 1280px no-repeat,
			var(--aw-bg);
	}
	.frame {
		display: flex;
		gap: 14px;
		max-width: 1440px;
		margin: 0 auto;
		padding: 20px;
	}
	main {
		flex: 1;
	}
	.skip {
		position: fixed;
		left: 20px;
		top: -60px;
		z-index: 2;
		padding: 10px 16px;
		border-radius: 8px;
		background: var(--aw-raise);
		color: var(--aw-bright);
	}
	.skip:focus {
		top: 8px;
	}
	.rail {
		position: sticky;
		top: 20px;
		display: flex;
		flex-direction: column;
		gap: 22px;
		flex: none;
		width: 220px;
		height: calc(100vh - 40px);
		padding: 20px 12px 16px;
		background: var(--aw-glass);
		-webkit-backdrop-filter: var(--aw-blur);
		backdrop-filter: var(--aw-blur);
		border: 1px solid var(--aw-hair);
		border-radius: var(--aw-radius-panel);
	}
	.lockup {
		display: flex;
		align-items: center;
		gap: 8px;
		margin-left: 8px;
		border-radius: 6px;
		width: fit-content;
		color: var(--aw-bright);
		font: 600 15px/1.2 var(--aw-font-display);
	}
	.lockup img {
		width: 28px;
		height: 28px;
	}
	.rail nav {
		display: flex;
		flex-direction: column;
		gap: 4px;
	}
	.rail nav a {
		display: flex;
		align-items: center;
		justify-content: space-between;
		height: 40px;
		padding: 0 12px;
		border-radius: 10px;
	}
	.rail nav a:hover {
		background: var(--aw-field);
	}
	.rail nav a[aria-current] {
		background: var(--aw-tint);
		color: var(--aw-bright);
		font-weight: 600;
	}
	.count {
		font: var(--aw-text-label);
	}
	.who {
		display: flex;
		align-items: center;
		gap: 10px;
		margin-top: auto;
		padding: 0 8px;
	}
	.face {
		display: grid;
		place-items: center;
		width: 32px;
		height: 32px;
		flex: none;
		border-radius: 50%;
		background: var(--aw-raise);
		color: var(--aw-bright);
		font-weight: 600;
	}
	.name {
		min-width: 0;
		flex: 1;
		font: var(--aw-text-small);
	}
	.name b {
		display: block;
		overflow: hidden;
		text-overflow: ellipsis;
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.who button {
		padding: 8px 0;
		border: 0;
		border-radius: 6px;
		background: none;
		font: var(--aw-text-small);
		cursor: pointer;
	}
	.who button:hover {
		color: var(--aw-bright);
		text-decoration: underline;
	}
	.tabs {
		display: none;
	}
	.wait {
		display: grid;
		place-items: center;
		min-height: 100vh;
	}
	.toasts {
		position: fixed;
		right: 20px;
		bottom: 20px;
		z-index: 3;
		display: flex;
		flex-direction: column;
		gap: 12px;
		width: 380px;
		max-width: calc(100vw - 32px);
	}
	.toast {
		position: relative;
		display: flex;
		gap: 10px;
		justify-content: space-between;
		padding: 16px 12px 16px 37px;
		border: 1px solid var(--aw-hair);
		border-radius: 12px;
		background: var(--aw-glass-solid);
		box-shadow: var(--aw-shadow-dialog);
	}
	.toast b {
		display: block;
		margin-bottom: 4px;
		font: var(--aw-text-data-strong);
		color: var(--aw-bright);
	}
	.toast::before {
		content: '';
		position: absolute;
		left: 17px;
		top: 23px;
		width: 8px;
		height: 8px;
		border-radius: 50%;
		background: var(--aw-ok);
	}
	.toast.error::before {
		background: var(--aw-err);
	}
	.toast button {
		align-self: flex-start;
		width: 28px;
		height: 28px;
		border: 0;
		border-radius: 6px;
		background: none;
		cursor: pointer;
	}
	.toast button:hover {
		background: var(--aw-hover);
	}
	@media (max-width: 999px) {
		.glow {
			background:
				url('#lib/art/glow-phone.svg') -60px 230px / 700px 700px no-repeat,
				var(--aw-bg);
		}
		.rail {
			display: none;
		}
		.frame {
			padding: 16px 16px calc(80px + env(safe-area-inset-bottom));
		}
		.tabs {
			position: fixed;
			left: 0;
			right: 0;
			bottom: 0;
			z-index: 1;
			display: flex;
			justify-content: space-around;
			height: calc(64px + env(safe-area-inset-bottom));
			padding: 0 6px env(safe-area-inset-bottom);
			border-top: 1px solid var(--aw-hair);
			background: var(--aw-glass-solid);
		}
		.tabs a {
			position: relative;
			display: grid;
			place-items: center;
			flex: 1;
			font: var(--aw-text-label);
		}
		.tabs a[aria-current] {
			color: var(--aw-bright);
			font-weight: 600;
		}
		.tabs a[aria-current]::before {
			content: '';
			position: absolute;
			top: 14px;
			width: 24px;
			height: 3px;
			border-radius: 2px;
			background: var(--aw-magenta);
		}
		.toasts {
			left: 16px;
			right: 16px;
			bottom: calc(76px + env(safe-area-inset-bottom));
			width: auto;
		}
	}
</style>
