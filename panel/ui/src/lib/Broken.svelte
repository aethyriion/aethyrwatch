<script lang="ts">
	import Banner from '#lib/Banner.svelte';
	import { goBack } from '#lib/questions.ts';
	import type { Server } from '#lib/types.ts';

	/** What to do when an update and the rollback both failed. */
	let { server: s }: { server: Server } = $props();
</script>

{#if s.broken}
	<Banner tone="error" title="The update and the rollback both failed">
		{s.label} needs a person, and nobody can play until then.
		{#if s.broken.failed}The newest version, {s.broken.failed}, is one that failed here, so there is nothing newer to try.
		{:else if s.update}A newer version, {s.update.id}, is ready and was not tried here.{/if}
		When going back does not work either, follow “When a rollback failed” in agent/README.md.
		{#snippet action()}<button class="button" onclick={() => goBack(s)}>Go back to the previous version</button>{/snippet}
	</Banner>
{/if}
