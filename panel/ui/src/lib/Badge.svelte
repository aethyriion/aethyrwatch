<script lang="ts">
	import type { Snippet } from 'svelte';

	let { tone = 'neutral', children }: { tone?: 'live' | 'good' | 'warning' | 'error' | 'neutral'; children: Snippet } = $props();
</script>

<span class="badge {tone}"><i aria-hidden="true"></i>{@render children()}</span>

<style>
	.badge {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		min-height: 26px;
		padding: 0 10px;
		border-radius: 8px;
		background: var(--aw-field);
		color: var(--aw-bright);
		font: var(--aw-text-small);
		white-space: nowrap;
	}
	i {
		width: 7px;
		height: 7px;
		border-radius: 50%;
		background: var(--aw-fg);
	}
	.live i {
		background: var(--aw-cyan);
	}
	.good {
		background: var(--aw-ok-tint);
		color: var(--aw-ok);
	}
	.warning {
		background: var(--aw-warn-tint);
		color: var(--aw-warn);
	}
	.error {
		background: var(--aw-err-tint);
		color: #ff7d88;
	}
	.good i,
	.warning i,
	.error i {
		background: currentColor;
	}
</style>
