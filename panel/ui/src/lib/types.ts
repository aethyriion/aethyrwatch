/** The Go program's internal/hub/view.go and internal/images/label.go have the same types. */
export type Role = 'admin' | 'moderator';
export type State = 'live' | 'down' | 'updating' | 'restarting' | 'starting' | 'offline' | 'too_new';

export interface Player {
	account: string;
	name: string;
	state: 'menu' | 'queue' | 'match';
	match?: string;
	hero?: string;
	suspect?: boolean;
}

export interface Match {
	id: string;
	label: string;
	queue: string;
	map: string;
	mode: string;
	phase: 'playing' | 'loading' | 'waiting';
	began: number;
	players: number;
}

export interface Operation {
	id: string;
	kind: 'update' | 'restart';
	phase: string;
	actor?: string;
	old: string;
	new: string;
	began: string;
	ended?: string;
	deadline: string | null;
	size: number;
	steps: { key: string; at: string }[];
	waiting: number;
	matches: number;
	ok: boolean;
	/** It goes on from a failed rollback: no backup is made, and nobody plays. */
	from_copy: boolean;
	/** Going back failed too. */
	lost: boolean;
	detail?: string;
}

export interface Update {
	digest: string;
	id: string;
	version: string;
	old_id: string;
	old_version: string;
	usable: boolean;
	blocked: string;
	size: number;
	new_pack: boolean;
	pack: string;
	old_pack: string;
	same: boolean;
	skipped: string;
	changes: { key: string; what: string; result: string; detail: string }[];
	/** This server was updated to it before, and did not run after that. */
	failed: boolean;
	launcher: 'keep' | 'warn' | 'try' | 'new';
}

export interface Server {
	name: string;
	label: string;
	state: State;
	seen_at: string;
	players: number;
	matches: number;
	/** The players in matches; null: not known. */
	in_matches: number | null;
	searching: number;
	signed_in: number;
	waiting: number;
	limit: number;
	accounts: number | null;
	player_list: Player[] | null;
	match_list: Match[] | null;
	version: string;
	started: string;
	operation: Operation | null;
	error?: string;
	machine?: {
		cpus: number;
		cpu_percent: number;
		steal_percent: number;
		memory_total_bytes: number;
		memory_available_bytes: number;
		disk_total_bytes: number;
		disk_free_bytes: number;
		skipped_percent: number | null;
		refused_today: number;
	};
	backup?: { stored: string | null; size: number };
	update?: Update;
	/** Why the panel cannot look for a new version. */
	no_updates?: string;
	last_operation?: Operation;
	/** An update failed, and going back too: what it can go back to, and the newest version, when it is one that failed. */
	broken?: { failed: string; digest: string; id: string; version: string };
	/** Its agent can change what players have. */
	profiles?: boolean;
}

/** What a player has: internal/web/profile.go. */
export interface Profile {
	has: { level: number; credits: number; comp_points: number; league_tokens: number; boxes: { type: number; name: string; count: number }[] };
	event: string;
	season: number;
	ratings: Record<string, number>;
	heroes: { id: string; name: string }[];
	events: string[];
	box_types: { id: number; name: string }[];
}

export interface Account {
	name: string;
	banned: boolean;
	admin: boolean;
	in_lobby: boolean;
	suspended_until?: string;
	reason?: string;
}

export interface Entry {
	seq: number;
	at: string;
	actor: string;
	/** Who the actor is to the sign-in service. */
	subject?: string;
	role: Role | 'agent' | 'visitor';
	server: string;
	action: string;
	text: string;
	detail: string;
	result: 'asked' | 'ok' | 'failed' | 'unknown';
}
