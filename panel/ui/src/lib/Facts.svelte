<script lang="ts">
	let { facts, bold = false }: { facts: [string, string][]; bold?: boolean } = $props();
</script>

<dl class={{ bold }}>
	{#each facts as [label, value] (label)}
		<div>
			<dt>{label}</dt>
			<dd>{value}</dd>
		</div>
	{/each}
</dl>

<style>
	div {
		display: flex;
		justify-content: space-between;
		gap: 16px;
		padding: 12px 0 20px;
		border-top: 1px solid var(--aw-hair);
	}
	div:last-child {
		padding-bottom: 0;
	}
	dd {
		color: var(--aw-bright);
		text-align: right;
	}
	@media (max-width: 999px) {
		div {
			padding: 10px 0;
		}
		div:last-child {
			padding-bottom: 6px;
		}
	}
</style>
