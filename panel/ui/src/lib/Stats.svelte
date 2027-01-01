<script lang="ts" module>
	export interface Fact {
		label: string;
		value: string;
		note?: string;
		/** The whole value for the phone's list, where there is no room for a note. */
		line?: string;
		tone?: 'warn' | 'dim';
	}
</script>

<script lang="ts">
	let { facts, columns = facts.length }: { facts: Fact[]; columns?: number } = $props();
</script>

<!-- Figures side by side. On a phone they are a list. -->
<dl class="stats" style:--columns={columns}>
	{#each facts as f, i (f.label)}
		<div class={[f.tone, { first: i % columns === 0 }]}>
			<dt>{f.label}</dt>
			<dd class="wide"><b>{f.value}</b>{#if f.note}&nbsp;<span>{f.note}</span>{/if}</dd>
			<dd class="phone">{f.line ?? (f.note ? `${f.value} ${f.note}` : f.value)}</dd>
		</div>
	{/each}
</dl>

<style>
	.stats {
		display: grid;
		grid-template-columns: repeat(var(--columns), minmax(0, 1fr));
	}
	.stats > div {
		position: relative;
		min-height: 88px;
		padding: 21px 8px 0 20px;
	}
	.stats > div:not(.first)::before {
		content: '';
		position: absolute;
		left: 0;
		top: 22px;
		width: 1px;
		height: 44px;
		background: var(--aw-hair);
	}
	dt {
		font: var(--aw-text-label);
		margin-bottom: 4px;
	}
	dd {
		white-space: nowrap;
	}
	b {
		font: var(--aw-text-value);
		letter-spacing: -0.02em;
		color: var(--aw-bright);
	}
	span {
		font: var(--aw-text-small);
	}
	.warn b,
	.warn .phone {
		color: var(--aw-warn);
	}
	.dim b {
		color: var(--aw-dim);
	}
	.phone {
		display: none;
	}
	@media (max-width: 1279px) and (min-width: 1000px) {
		.stats {
			grid-template-columns: repeat(3, minmax(0, 1fr));
		}
	}
	@media (max-width: 999px) {
		.stats {
			display: block;
		}
		.stats > div {
			display: flex;
			justify-content: space-between;
			gap: 12px;
			min-height: 41px;
			padding: 10px 0;
			border-top: 1px solid var(--aw-hair);
		}
		.stats > div:not(.first)::before {
			display: none;
		}
		dt {
			font: var(--aw-text-label);
			margin: 0;
		}
		.wide {
			display: none;
		}
		.phone {
			display: block;
			color: var(--aw-bright);
			font: var(--aw-text-label);
			text-align: right;
		}
	}
</style>
