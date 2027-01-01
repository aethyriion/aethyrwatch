<script lang="ts">
	import type { Snippet } from 'svelte';

	let { tone, title, children, action }: { tone: 'error' | 'warning' | 'info'; title: string; children: Snippet; action?: Snippet } = $props();
</script>

<section class="banner {tone}" role={tone === 'info' ? 'status' : 'alert'}>
	<i aria-hidden="true"></i>
	<div>
		<h2>{title}</h2>
		<p class="reading">{@render children()}</p>
	</div>
	{#if action}<div class="push">{@render action()}</div>{/if}
</section>

<style>
	.banner {
		display: flex;
		align-items: center;
		gap: 16px;
		padding: 16px 20px;
		border: 1px solid var(--tone);
		border-radius: var(--aw-radius-panel);
		background: var(--aw-glass-solid);
	}
	.error {
		--tone: var(--aw-err);
	}
	.warning {
		--tone: var(--aw-warn);
	}
	.info {
		--tone: var(--aw-fg);
	}
	i {
		flex: none;
		width: 10px;
		height: 10px;
		border-radius: 50%;
		background: var(--tone);
	}
	h2 {
		font: var(--aw-text-data-title);
		letter-spacing: 0;
		margin-bottom: 4px;
	}
	@media (max-width: 999px) {
		.banner {
			flex-wrap: wrap;
		}
		.banner > div {
			flex: 1;
		}
		.banner > .push {
			display: grid;
			flex: 1 0 100%;
		}
	}
</style>
