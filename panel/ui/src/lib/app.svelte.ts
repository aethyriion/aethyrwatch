import type { Role, Server } from '#lib/types.ts';

export interface Values {
	text: string;
	reason: string;
	until: string;
	name: string;
	password: string;
}

/** A question before something is done. body is a function, so that its counts stay right while the dialog is open. */
export interface Question {
	title: string;
	body?: () => string;
	button: string;
	danger?: boolean;
	/** What the person types or chooses. */
	until?: boolean;
	reason?: string; // the help below it
	name?: string; // the label of a one-line field
	nameHelp?: string;
	password?: boolean;
	text?: { label: string; help: string; value: string };
	/** A second way, such as "Restart now". */
	other?: { button: string; run: () => void };
	run: (v: Values) => Promise<void>;
}

export interface Toast {
	id: number;
	tone: 'good' | 'error';
	title: string;
	text: string;
}

/** Failure is an answer of the panel that is not a success. */
export class Failure extends Error {
	constructor(
		readonly status: number,
		text: string
	) {
		super(text);
	}
	/** The request was sent and its answer never came. */
	get unknown() {
		return this.status === 504 || this.status === 0;
	}
}

class App {
	me = $state.raw<{ name: string; role: Role; csrf: string; metrics?: string } | null>(null);
	servers = $state.raw<Server[] | null>(null);
	/** The panel's own connection to the browser. */
	connected = $state(false);
	now = $state(Date.now());
	/** The IDs of the server that the lists are about, and of the one whose update is asked about. */
	chosen = $state('');
	question = $state.raw<Question | null>(null);
	updating = $state('');
	toasts = $state<Toast[]>([]);
	/** What was being done when an answer got lost. */
	lost = $state<{ what: string; look: string } | null>(null);
	/** Counts up when something was changed, so that pages read their lists again. */
	changes = $state(0);

	admin = $derived(this.me?.role === 'admin');
	/** The server that the lists are about. */
	server = $derived(this.servers?.find((s) => s.id === this.chosen) ?? this.servers?.[0] ?? null);

	#skew = 0;
	#wait = 1000;
	#last = 0;

	async start() {
		setInterval(() => (this.now = Date.now() + this.#skew), 1000);
		try {
			this.me = await this.get('/api/me');
		} catch (e) {
			if (e instanceof Failure && e.status === 401) return;
			setTimeout(() => location.reload(), 5000);
			return;
		}
		this.#listen();
	}

	#listen() {
		const ws = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/api/live`);
		ws.onmessage = (m) => {
			const { now, servers } = JSON.parse(m.data);
			this.#skew = new Date(now).getTime() - Date.now();
			this.now = Date.now() + this.#skew;
			this.servers = servers;
			this.connected = true;
			this.#wait = 1000;
		};
		ws.onclose = (e) => {
			this.connected = false;
			if (e.code === 4401) {
				location.assign('/auth/login');
				return;
			}
			if (e.code === 4403) {
				location.reload(); // the person's role is another one now
				return;
			}
			setTimeout(() => this.#again(), this.#wait);
			this.#wait = Math.min(this.#wait * 2, 15_000);
		};
	}

	async #again() {
		try {
			await this.get('/api/me'); // a session that is over leads to the sign-in
		} catch (e) {
			if (e instanceof Failure && e.status === 401) return;
		}
		this.#listen();
	}

	async #ask(method: string, path: string, body?: unknown) {
		let res: Response;
		try {
			res = await fetch(path, {
				method,
				headers: method === 'GET' ? {} : { 'Content-Type': 'application/json', 'X-CSRF-Token': this.me?.csrf ?? '' },
				body: method === 'GET' ? undefined : JSON.stringify(body ?? {})
			});
		} catch {
			throw new Failure(0, 'The panel does not answer.');
		}
		if (res.status === 401) location.assign('/auth/login');
		const text = await res.text();
		let answer;
		try {
			answer = text ? JSON.parse(text) : {};
		} catch {
			answer = { error: 'The panel does not answer.' };
		}
		if (!res.ok) throw new Failure(res.status === 502 && !answer.error ? 0 : res.status, sentence(answer.error ?? ''));
		return { status: res.status, ...answer };
	}

	get(path: string) {
		return this.#ask('GET', path);
	}

	post(path: string, body?: unknown) {
		return this.#ask('POST', path, body);
	}

	/** act changes something on a server. what says it for a lost answer: "kesk was being kicked". */
	async act(server: Server, action: string, body: unknown, what: string, look = 'Look at the page before you try again.') {
		try {
			const res = await this.post(`/api/servers/${server.id}/actions/${action}`, body);
			this.changes++;
			return res;
		} catch (e) {
			if (e instanceof Failure && e.unknown) {
				this.lost = { what, look };
				this.changes++;
				return null;
			}
			throw e;
		}
	}

	toast(tone: Toast['tone'], title: string, text: string) {
		const id = ++this.#last;
		this.toasts.push({ id, tone, title, text });
		setTimeout(() => this.drop(id), tone === 'error' ? 12_000 : 6000);
	}

	drop(id: number) {
		this.toasts = this.toasts.filter((t) => t.id !== id);
	}

	ask(question: Question) {
		this.question = question;
	}

	async signOut() {
		const { next } = await this.post('/api/logout');
		location.assign(next || '/auth/login');
	}
}

export function sentence(text: string): string {
	return text && text[0].toUpperCase() + text.slice(1) + (/[.!?]$/.test(text) ? '' : '.');
}

/** groups counts the players by what they do. Before the list is there, and without the server's own count of those in matches, only the totals are known. */
export function groups(s: Server) {
	const list = s.player_list;
	const match = list ? list.filter((p) => p.state === 'match').length : (s.in_matches ?? 0);
	const queue = list ? list.filter((p) => p.state === 'queue').length : s.searching;
	const total = list ? list.length : s.players;
	return { match, queue, menu: Math.max(0, total - match - queue), total, known: list !== null || s.in_matches !== null };
}

export function answers(s: Server): boolean {
	return s.state !== 'offline' && s.state !== 'too_new';
}

export const app = new App();
