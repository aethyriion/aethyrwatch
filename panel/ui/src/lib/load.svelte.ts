import { app } from '#lib/app.svelte.ts';

/** load reads something for a page, again after every change and for another server. Give no path to read nothing. */
export function load<T>(path: () => string | null | undefined) {
	let value = $state.raw<T | null>(null);
	let error = $state('');
	let last = '';
	// The server is a new object with every live message. The path is a text, which stays the same.
	const now = $derived(path());
	$effect(() => {
		void app.changes;
		const asked = now;
		if (asked !== last) {
			value = null; // it was about something else
			error = '';
			last = asked ?? '';
		}
		if (!asked) return;
		app.get(asked).then(
			(r) => {
				if (now !== asked) return;
				value = r;
				error = '';
			},
			(e) => now === asked && (error = e.message)
		);
	});
	return {
		get value() {
			return value;
		},
		get error() {
			return error;
		}
	};
}
