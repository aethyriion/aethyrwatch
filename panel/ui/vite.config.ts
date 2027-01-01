import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import { defineConfig } from 'vite';

export default defineConfig({
	plugins: [
		sveltekit({
			compilerOptions: { runes: true },
			// The Go program serves the one page for every address.
			adapter: adapter({ pages: '../web/dist', assets: '../web/dist', fallback: 'index.html' })
		})
	],
	build: { assetsInlineLimit: 0 } // the content policy allows no data: addresses
});
