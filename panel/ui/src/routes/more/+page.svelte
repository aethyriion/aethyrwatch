<script lang="ts">
	import { app } from '#lib/app.svelte.ts';
	import Head from '#lib/Head.svelte';
</script>

<Head title={app.admin ? 'More' : 'Me'} />
{#if app.admin}
	<nav class="panel" aria-label="More pages">
		<a href="/game">Game</a>
		<a href="/settings">Settings</a>
		<a href="/audit">Audit log</a>
	</nav>
{/if}
<section class="panel me" aria-label="You">
	<div><b class="strong">{app.me?.name}</b><p>{app.admin ? 'Admin' : 'Moderator'}</p></div>
	<button class="button push" onclick={() => app.signOut()}>Sign out</button>
</section>

<style>
	nav.panel {
		padding: 4px 16px;
	}
	nav a {
		display: flex;
		align-items: center;
		height: 56px;
		color: var(--aw-bright);
	}
	nav a + a {
		border-top: 1px solid var(--aw-hair);
	}
	.me {
		display: flex;
		align-items: center;
	}
	.me p {
		font: var(--aw-text-small);
	}
</style>
