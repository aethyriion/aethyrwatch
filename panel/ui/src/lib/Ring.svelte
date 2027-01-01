<script lang="ts">
	/** A ring that shows how far a step is. part is from 0 to 1. */
	let { size = 28, width = 5, part = 1, tone = 'free', dot = false }: { size?: number; width?: number; part?: number; tone?: 'ok' | 'magenta' | 'warn' | 'err' | 'free'; dot?: boolean } = $props();
	const r = $derived((size - width) / 2);
	const round = $derived(2 * Math.PI * r);
</script>

<svg width={size} height={size} viewBox="0 0 {size} {size}" aria-hidden="true" class={tone}>
	<circle cx={size / 2} cy={size / 2} {r} stroke-width={width} class="free" />
	{#if tone !== 'free'}
		<circle cx={size / 2} cy={size / 2} {r} stroke-width={width} class="part" stroke-dasharray="{round * part} {round}" transform="rotate(-90 {size / 2} {size / 2})" />
	{/if}
	{#if dot}<circle cx={size / 2} cy={size / 2} r="5" class="dot" />{/if}
</svg>

<style>
	svg {
		flex: none;
		display: block;
	}
	circle {
		fill: none;
	}
	.free {
		stroke: var(--aw-raise);
	}
	.free circle.free {
		stroke: var(--aw-hair);
	}
	.part {
		stroke: var(--tone);
	}
	.dot {
		fill: var(--tone);
	}
	.ok {
		--tone: var(--aw-ok);
	}
	.magenta {
		--tone: var(--aw-magenta);
	}
	.warn {
		--tone: var(--aw-warn);
	}
	.err {
		--tone: var(--aw-err);
	}
</style>
