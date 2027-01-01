<script lang="ts">
	import { app, answers } from '#lib/app.svelte.ts';
	import Banner from '#lib/Banner.svelte';
	import { old } from '#lib/facts.ts';
	import { clock, span } from '#lib/format.ts';
	import { phone } from '#lib/phone.ts';
	import type { Server } from '#lib/types.ts';

	/** What is wrong with a server, or in the way. */
	let { server: s }: { server: Server } = $props();
	const failed = $derived(s.last_operation && !s.last_operation.ok && s.last_operation.detail?.includes('THE ROLLBACK FAILED TOO') && s.state === 'down');
</script>

{#if s.state === 'offline'}
	{#if phone.current}
		<Banner tone="error" title="No answer since {clock(s.seen_at)}">The panel cannot see or change this server. The game may still be running.</Banner>
	{:else}
		<Banner tone="error" title="{s.label} stopped answering at {clock(s.seen_at)}, {span(app.now - new Date(s.seen_at).getTime())} ago">
			The panel cannot see or change this server. The game may still be running, since players do not connect through the panel. This page recovers by itself when the agent is back.
		</Banner>
	{/if}
{:else if s.state === 'too_new'}
	<Banner tone="info" title="This agent is newer than the panel">{s.label} runs, but the panel sends it nothing until the panel is updated.</Banner>
{:else if failed}
	<Banner tone="error" title="The update and the rollback both failed">{s.label} is down and needs a person. Nobody can play. Open the hosting provider’s console and follow infra/servers/README.md.</Banner>
{:else if s.state === 'down'}
	<Banner tone="error" title="{s.label} is down">
		Its agent answers, but the game server does not, so nobody can play.{#if s.error} The agent says: {s.error}.{/if}
	</Banner>
{:else if s.state === 'starting'}
	<Banner tone="info" title="{s.label} starts for the first time">The agent downloads the server and its data. That can take a while.</Banner>
{:else if s.operation}
	<Banner tone="warning" title="{s.operation.kind === 'update' ? 'An update' : 'A restart'} is running">
		Restart, backup, changes to the sign-in limit and the deletion of accounts are refused until it is over.
		{#snippet action()}<a class="button" href="/servers/{s.name}/update">See progress</a>{/snippet}
	</Banner>
{/if}
{#if s.no_updates}<Banner tone="warning" title="The panel cannot look for new versions">{s.no_updates}</Banner>{/if}
{#if app.admin && answers(s) && old(s, app.now)}
	<Banner tone="warning" title={s.backup?.stored ? `The last stored backup is ${Math.floor((app.now - new Date(s.backup.stored).getTime()) / 3_600_000)} hours old` : 'No backup is stored'}>
		The agent keeps trying. Check that the panel can reach the backup store.
	</Banner>
{/if}
