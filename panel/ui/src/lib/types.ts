/** The Go program's internal/hub/view.go and internal/images/label.go have the same types. */
export type Role = 'admin' | 'moderator';
export type State = 'live' | 'down' | 'updating' | 'restarting' | 'starting' | 'offline' | 'too_new';

/** Token is a server as its own settings show it, also before its agent connected. */
export interface Token {
	id: string;
	name: string;
	label: string;
	made: string;
	connected: boolean;
	seen: string | null;
	agent: string;
	public: boolean;
	temporary: boolean;
}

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
	/** What addresses have. It never changes. */
	id: string;
	/** What OTF, the backups, the metrics and the audit log call it. */
	name: string;
	/** What people see. An admin can change it. */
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
	/** A test server, which comes and goes. */
	temporary?: boolean;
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
	/** Its agent can change the game's rules. */
	game?: boolean;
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

/** What players can play: internal/web/game.go. */
export interface Queue {
	card: string;
	name: string;
	/** 0: the server-wide number counts. */
	players_to_start: number;
	fill_running: boolean;
	pairs_on: number;
	pairs: number;
	changed: boolean;
	competitive: boolean;
	/** In the Arcade: always, daily, event:NAMES or never */
	shown: string;
	/** The competitive queue of the season that runs. It has its own place in the menu. */
	season: boolean;
	modes: { mode: string; name: string; team_sizes: number[] | null }[] | null;
}

export interface Queues {
	players_to_start: number;
	queues: Queue[] | null;
	maps: { id: string; name: string }[];
	forced: { map: string; guid: string; forced: boolean; cannot_play: { card: string; name: string }[] | null };
	waits: { card: string; card_name: string; pick: string; pass: boolean; players: number; shown_s: number; waited_s: number }[] | null;
}

export interface Arcade {
	slots: { slot: number; group: string; name: string; why: string; event: string; own: { name: string } | null; plays: boolean; plays_why: string }[] | null;
	candidates: { group: string; name: string; source: string; available: boolean; why: string; slot: number; plays: boolean }[] | null;
}

export interface Seasons {
	season: { season: number; plays: boolean; plays_why: string };
	default: number;
	choices: { season: number; name: string; record: string; current: boolean }[] | null;
}

export interface RewardCode {
	code: string;
	label: string;
	status: 'active' | 'expired' | 'exhausted' | 'revoked';
	uses: number;
	/** 0: no limit */
	max_uses: number;
	per_account_limit: number;
	expires_at?: string;
	grants: { credits: number; comp_points: number; league_tokens: number; boxes: Record<string, number> | null; items: string[] | null };
}

export interface Rewards {
	economy: { mode: 'sandbox' | 'progression'; xp_multiplier: number };
	codes: RewardCode[] | null;
	box_types: { id: number; name: string }[];
}

export interface Changes {
	forced_map: { name: string } | null;
	players_to_start: number;
	settings: { name: string }[] | null;
	cards: { name: string; players_to_start: number; fill_running: boolean; pairs_changed: boolean }[] | null;
	arcade: { slot: number; name: string }[] | null;
	/** 0: the default */
	competitive_season: number;
	login_limit: number | null;
}

export interface Pair {
	map: string;
	map_name: string;
	mode: string;
	mode_name: string;
	on: boolean;
	unplayable: boolean;
	why: string;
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

/** One running match: internal/web/match.go. */
export interface MatchPlayer {
	account: string;
	name: string;
	hero: string;
	team: number;
	state: string;
}
export interface MatchDetails {
	id: string;
	label: string;
	card_name: string;
	map: string;
	mode: string;
	phase: string;
	elapsed_s: number;
	players: MatchPlayer[] | null;
}
export interface Entity {
	id: string;
	kind: 'player' | 'bot';
	account: string;
	team: number;
	position: [number, number, number];
	alive: boolean;
	health: number | null;
}
export interface Tools {
	bots: { account: string; name: string; hero: string; match: string; entity: string }[];
	entities: Entity[] | null;
	bodies: { guid: string; name: string; role: string; npc: boolean }[] | null;
}

/** A switch of the game server: internal/web/everybody.go. */
export interface Toggle {
	name: string;
	title: string;
	text: string;
	/** It spoils real matches. */
	test: boolean;
	choices: { value: string; text: string }[];
	now: string;
}
