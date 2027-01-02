import { app, groups, type Values } from '#lib/app.svelte.ts';
import { count, megabytes } from '#lib/format.ts';
import type { Account, Match, Queue, RewardCode, Server, Toggle, Token } from '#lib/types.ts';

/** fresh gives the server as it is now, so that a dialog's numbers follow it. */
const fresh = (s: Server) => app.servers?.find((v) => v.id === s.id) ?? s;

function playing(s: Server, account: string): Match | undefined {
	const id = fresh(s).player_list?.find((p) => p.account === account)?.match;
	return fresh(s).match_list?.find((m) => m.id === id);
}

function online(s: Server, account: string): boolean {
	return fresh(s).player_list?.some((p) => p.account === account) ?? false;
}

/** cancelled says what a ban or a suspension does to the match that the player is in. */
function cancelled(s: Server, account: string): string {
	const m = playing(s, account);
	return m ? ` They are in ${m.label} now, so that match is cancelled: all ${count(m.players, 'player')} go back to the menu` : '';
}

const list = 'Look at the player list before you try again.';

export function kick(s: Server, account: string) {
	app.ask({
		title: `Kick ${account}?`,
		body: () => {
			const m = playing(s, account);
			return `They are signed out now${m ? ` and leave ${m.label}` : ''}. They can sign in again straight away.`;
		},
		button: `Kick ${account}`,
		run: async () => {
			if (await app.act(s, 'kick', { name: account }, `${account} was being kicked. The kick may have worked`, list)) app.toast('good', `${account} was kicked`, 'They can sign in again.');
		}
	});
}

export function silence(s: Server, account: string) {
	app.ask({
		title: `Silence ${account}?`,
		body: () => `${account} cannot use chat or team voice. Group chat and whispers to friends still work, and they can keep playing.`,
		until: true,
		reason: 'The player sees this reason.',
		button: `Silence ${account}`,
		run: async (v) => {
			if (await app.act(s, 'silence', { name: account, until: v.until, reason: v.reason }, `${account} was being silenced. It may have worked`, list))
				app.toast('good', `${account} is silenced`, 'They can keep playing.');
		}
	});
}

export function unsilence(s: Server, account: string) {
	app.ask({
		title: `Let ${account} chat again?`,
		body: () => 'If they are silenced, that ends now. If they are not, nothing changes.',
		button: 'Lift silence',
		run: async () => {
			if (await app.act(s, 'unsilence', { name: account }, `the silence of ${account} was being lifted. It may have worked`)) app.toast('good', `${account} can chat again`, 'It works straight away.');
		}
	});
}

export function suspend(s: Server, account: string) {
	app.ask({
		title: `Suspend ${account}?`,
		body: () => {
			const c = cancelled(s, account);
			return `${account} cannot sign in until the time is up.${c ? `${c} and nobody gets a result.` : online(s, account) ? ' They are signed out now.' : ''}`;
		},
		danger: true,
		until: true,
		reason: 'For staff only. The player does not see it.',
		button: `Suspend ${account}`,
		run: async (v) => {
			if (await app.act(s, 'suspend', { name: account, until: v.until, reason: v.reason }, `${account} was being suspended. It may have worked`, list))
				app.toast('good', `${account} is suspended`, 'They cannot sign in until the time is up.');
		}
	});
}

export function ban(s: Server, account: string) {
	app.ask({
		title: `Ban ${account}?`,
		body: () => {
			const c = cancelled(s, account);
			return `${account} can no longer sign in, until someone lifts the ban.${c ? `${c}, nobody gets a result, and the others see that a cheater was found.` : online(s, account) ? ' They are signed out now.' : ''}`;
		},
		danger: true,
		reason: 'For staff only. The player does not see it.',
		button: `Ban ${account}`,
		run: async (v) => {
			if (await app.act(s, 'ban', { name: account, reason: v.reason }, `${account} was being banned. The ban may have worked`, list)) app.toast('good', `${account} is banned`, 'They cannot sign in any more.');
		}
	});
}

export function banAddresses(s: Server, account: string) {
	app.ask({
		title: `Ban ${account} and their addresses?`,
		body: () => `${account} can no longer sign in, and neither can anybody else from the addresses they signed in from. That can be their whole home, or strangers who share an address with them.`,
		danger: true,
		reason: 'For staff only. The player does not see it.',
		button: 'Ban with addresses',
		run: async (v) => {
			if (await app.act(s, 'ban-addresses', { name: account, reason: v.reason }, `${account} was being banned. The ban may have worked`, list)) app.toast('good', `${account} is banned with their addresses`, 'They cannot sign in any more.');
		}
	});
}

export function testBan(s: Server, account: string) {
	app.ask({
		title: `Try out a ban on ${account}?`,
		body: () => `They are signed out now, and their next sign-in is refused as if they were banned. The one after that works again.${cancelled(s, account) ? ` ${cancelled(s, account)}.` : ''}`,
		button: 'Try it out',
		run: async () => {
			if (await app.act(s, 'test-ban', { name: account }, `a ban was being tried out on ${account}. It may have worked`)) app.toast('good', `${account} is banned for one sign-in`, '');
		}
	});
}

export function lift(s: Server, a: Account) {
	const what = a.banned ? 'ban' : 'suspension';
	app.ask({
		title: `Lift the ${what} of ${a.name}?`,
		body: () => 'They can sign in again straight away.',
		button: `Lift ${what}`,
		run: async () => {
			if (await app.act(s, a.banned ? 'unban' : 'unsuspend', { name: a.name }, `the ${what} of ${a.name} was being lifted. It may have worked`)) app.toast('good', `The ${what} is lifted`, `${a.name} can sign in again.`);
		}
	});
}

export function endMatch(s: Server, m: Match) {
	const now = () => fresh(s).match_list?.find((v) => v.id === m.id);
	app.ask({
		title: `End ${m.label}?`,
		body: () => (now() ? `All ${count(now()!.players, 'player')} go back to the menu and lose the match as if they had left it. There is no way to resume it.` : 'This match is over already.'),
		danger: true,
		button: `End ${m.label}`,
		run: async () => {
			if (!now()) {
				app.toast('error', `${m.label} was not ended`, 'It was already over.');
				return;
			}
			const res = await app.act(s, 'end-match', { id: m.id }, `${m.label} was being ended. It may have worked`, 'Look at the match list before you try again.');
			if (res) app.toast('good', `${m.label} was ended`, `${count(res.result?.sent_home ?? m.players, 'player')} went back to the menu.`);
		}
	});
}

export function restart(s: Server) {
	app.ask({
		title: `Restart ${s.label}?`,
		body: () =>
			`New players wait in the login queue. The ${count(fresh(s).players, 'player')} online get a notice and up to 20 minutes to finish. After that, matches still running are cut off and everyone is disconnected.`,
		button: 'Restart',
		other: { button: 'Restart now…', run: () => restartNow(s) },
		run: async () => {
			if (await app.act(s, 'restart', { now: false }, 'the restart was being started. It may have begun')) app.toast('good', 'The restart has begun', `${s.label} waits for its matches first.`);
		}
	});
}

function restartNow(s: Server) {
	app.ask({
		title: `Restart ${s.label} now?`,
		body: () => {
			const g = groups(fresh(s));
			const cut = g.match ? `${count(fresh(s).matches, 'match', 'matches')} with ${count(g.match, 'player')} are cut off, and all` : 'All';
			return `${cut} ${count(g.total, 'player')} are disconnected straight away. Nobody is warned.`;
		},
		danger: true,
		button: 'Restart now',
		run: async () => {
			if (await app.act(s, 'restart', { now: true }, 'the restart was being started. It may have begun')) app.toast('good', 'The restart has begun', `${s.label} is back in a minute or two.`);
		}
	});
}

export async function backUp(s: Server) {
	try {
		const res = await app.act(s, 'backup', {}, 'a backup was being made. It may have worked', 'Look at the time of the last backup before you try again.');
		if (res?.status === 202) app.toast('good', 'The backup takes longer', 'It goes on. The audit log will have its result.');
		else if (res) app.toast('good', 'Backup stored', `${s.label}${res.result?.size ? `, ${megabytes(res.result.size)}` : ''}, encrypted.`);
	} catch (e) {
		app.toast('error', 'The backup was not stored', (e as Error).message);
	}
}

export function update(s: Server, launcher: boolean) {
	const u = s.update!;
	app.ask({
		title: `Update ${s.label} to ${u.id}?`,
		body: () => `A backup is made first. Players get up to 20 minutes to finish, then everyone is disconnected. If the new version is not healthy, ${u.old_id} comes back by itself.`,
		button: 'Update',
		run: async () => {
			if (await app.act(s, 'update', { digest: u.digest, launcher }, 'the update was being started. It may have begun')) app.toast('good', 'The update has begun', `${s.label} downloads ${u.id} first.`);
		}
	});
}

export function goBack(s: Server) {
	const b = s.broken!;
	app.ask({
		title: `Go back to ${b.id}?`,
		body: () => `The agent puts the accounts back as they were just before the update, and starts ${b.id}${b.version ? `, OpenWatch ${b.version}` : ''}. Players can sign in once it is healthy.`,
		button: 'Go back',
		run: async () => {
			if (await app.act(s, 'update', { digest: b.digest }, 'the way back was being started. It may have begun')) app.toast('good', 'The way back has begun', `${s.label} gets ${b.id} and its accounts back.`);
		}
	});
}

export function cancel(s: Server, kind: string) {
	app.ask({
		title: `Cancel the ${kind}?`,
		body: () => `${s.label} goes on with the version that runs now. The sign-in limit goes back, and players in the login queue get in.`,
		button: `Cancel the ${kind}`,
		run: async () => {
			if (await app.act(s, 'cancel', {}, `the ${kind} was being cancelled. It may have worked`)) app.toast('good', `The ${kind} is cancelled`, 'Nothing was changed.');
		}
	});
}

export function limit(s: Server, n: number) {
	app.ask({
		title: n ? `Set the limit to ${n}?` : 'Take the limit away?',
		body: () => {
			const signed = fresh(s).signed_in;
			if (!n) return 'Anyone with an account can sign in at any time.';
			if (signed < n) return `${count(signed, 'player')} are signed in, so ${count(n - signed, 'more can', 'more can')} sign in. After that, players wait in the login queue.`;
			return `Nobody loses their place. ${count(signed, 'player')} are signed in, so nobody new gets in until fewer than ${n} are left.`;
		},
		button: n ? 'Set limit' : 'Take it away',
		run: async () => {
			if (await app.act(s, 'limit', { limit: n }, 'the sign-in limit was being set. It may have worked')) app.toast('good', n ? `The limit is ${n}` : 'There is no limit now', 'It works straight away.');
		}
	});
}

const saved = (s: Server) => (s.accounts === null ? 'saved' : count(s.accounts, 'saved', 'saved'));

export function invite(s: Server) {
	app.ask({
		title: 'Replace the invite code?',
		body: () => `The old code stops working for new accounts. The ${s.accounts === null ? 'accounts' : count(s.accounts, 'account')} that exist are not affected.`,
		name: 'New code',
		nameHelp: '6 to 64 letters, digits, - or _',
		button: 'Replace code',
		run: async (v) => {
			if (await app.act(s, 'replace-invite', { value: v.name }, 'the invite code was being replaced. It may have worked', 'Reveal the code before you try again.')) app.toast('good', 'The invite code is replaced', 'The old one no longer works.');
		}
	});
}

/** test marks a server as one that comes and goes, or takes the mark away. */
export function test(t: Token) {
	app.ask({
		title: t.temporary ? `Treat ${t.label} as a real server?` : `Is ${t.label} a test server?`,
		body: () =>
			t.temporary
				? 'Its figures are kept, its players get a history, updates are offered, and Discord hears when something is wrong with it.'
				: 'Nobody is told when it goes offline or stops making backups. Its figures and its players’ history are not kept, no update is offered, and it leaves the list ten minutes after its last answer.',
		button: t.temporary ? 'It is a real server' : 'It is a test server',
		danger: !t.temporary,
		run: async () => {
			await app.post(`/api/tokens/${t.id}/details`, { temporary: !t.temporary });
			app.changes++;
		}
	});
}

export function perCore(s: Server, value: string) {
	app.ask({
		title: `Allow ${value} ${value === '1' ? 'match' : 'matches'} per CPU core?`,
		body: () => `${s.label} has ${s.machine?.cpus ?? 'some'} cores. Matches that run now go on. More matches at once make skipped ticks likelier.`,
		button: 'Set',
		run: async () => {
			if (await app.act(s, 'matches-per-core', { value }, 'the setting was being changed. It may have worked')) app.toast('good', `${value} per core`, 'It works for the next match.');
		}
	});
}

export function event(s: Server, name: string) {
	const off = name === 'off';
	app.ask({
		title: off ? 'Turn the event off for everyone?' : `Turn on ${name} for everyone?`,
		body: () => `It applies to new accounts and all ${saved(s)} ones.`,
		button: off ? 'Turn off' : 'Turn on',
		run: async () => {
			if (await app.act(s, 'event', { event: name }, 'the event was being changed. It may have worked')) app.toast('good', off ? 'The event is off' : `${name} is on`, 'Players in the lobby see it now.');
		}
	});
}

const nameOf = (q: Queue) => q.name || `the queue without a name (${q.card.slice(-3)})`;
const look = 'Look at the Game page before you try again.';

/** playersToStart sets the number for every queue that has none of its own. */
export function playersToStart(s: Server, n: number, own: string[], done: () => void) {
	app.ask({
		title: n ? `Start a match with ${count(n, 'player')}?` : 'Start matches with full teams?',
		body: () =>
			(n === 1
				? 'One player who searches gets a match alone, at once.'
				: n
					? `A match starts as soon as ${n} players search in the same queue. That is all players together, not per team. Queues whose full teams are smaller still start with full teams.`
					: 'A match starts when both teams are full.') +
			' It counts from the next match, and stays after a restart.' +
			(own.length ? ` Not for ${own.join(', ')}: ${own.length === 1 ? 'it has a number' : 'they have numbers'} of their own.` : ''),
		button: 'Save',
		run: async () => {
			if (await app.act(s, 'players-to-start', { players: n }, 'the players to start were being changed. It may have worked', look)) {
				app.toast('good', n ? `Matches start with ${count(n, 'player')}` : 'Matches start with full teams', 'It counts from the next match.');
				done();
			}
		}
	});
}

export function forceMap(s: Server, map: { id: string; name: string } | null) {
	app.ask({
		title: map ? `Play only ${map.name} in every queue?` : 'Let every queue play its own maps again?',
		body: () => (map ? 'Queues that cannot play this map keep their own maps. Running matches do not change. It stays after a restart, until you stop it here.' : 'Running matches do not change.'),
		button: map ? 'Force this map' : 'Stop forcing',
		run: async () => {
			if (await app.act(s, 'force-map', { map: map?.id ?? 'none' }, 'the forced map was being changed. It may have worked', look))
				app.toast('good', map ? `Every queue plays ${map.name}` : 'No map is forced', 'It counts from the next match.');
		}
	});
}

/** slot puts a group into a slot of the Arcade, empties it, or gives it back to the game. */
export function slot(s: Server, n: number, group: { group: string; name: string } | 'none' | 'reset', done = () => {}) {
	const put = typeof group === 'object' ? group : null;
	app.ask({
		title: put ? `Put ${put.name || 'this group'} into slot ${n}?` : group === 'none' ? `Empty slot ${n}?` : n ? `Give slot ${n} back to the game?` : 'Give every slot back to the game?',
		body: () => 'Every player sees it at once. Somebody with the Play screen open may have to open it again. Players who search or play in a group that leaves go on.',
		button: put ? 'Put it there' : group === 'none' ? 'Empty it' : 'Give back',
		run: async () => {
			const body = group === 'reset' ? { slot: n } : { slot: n, card: put?.group ?? 'none' };
			if (await app.act(s, group === 'reset' ? 'arcade-reset' : 'arcade-slot', body, 'the Arcade was being changed. It may have worked', look)) {
				app.toast('good', 'The Arcade is changed', 'Players in the lobby see it now.');
				done();
			}
		}
	});
}

export function season(s: Server, n: number) {
	app.ask({
		title: `Play season ${n}?`,
		body: () => 'It is for everybody, at once. Each season has its own ratings: players have no rating in it, unless they played in it here before. The ratings of the season that runs now are kept and come back with it. A ban until the season ends, ends now.',
		button: `Play season ${n}`,
		danger: true,
		run: async () => {
			if (await app.act(s, 'season', { season: n }, 'the season was being changed. It may have worked', look)) app.toast('good', `Season ${n} runs`, 'Competitive matches that run now go on to their end.');
		}
	});
}

export function endCode(s: Server, c: RewardCode) {
	app.ask({
		title: `End the code ${c.code}?`,
		body: () => 'Nobody can use it from now on, and it cannot be started again. Players keep what they got.',
		button: 'End it',
		danger: true,
		run: async () => {
			if (await app.act(s, 'reward-revoke', { code: c.code }, `the code ${c.code} was being ended. It may have worked`, look)) app.toast('good', `${c.code} has ended`, 'Nobody can use it any more.');
		}
	});
}

/** everybody overwrites a value of every account. The server's name is typed first. */
export function everybody(s: Server, action: 'level-all' | 'rank-all', what: string, body: object, done: () => void) {
	app.ask({
		title: `${what} for every account?`,
		body: () => `All ${s.accounts ?? ''} accounts on ${s.label} get it, and what they had is lost. A backup is made first, but it brings back the whole server, not this alone: whatever happened since then would be lost too.`,
		danger: true,
		name: 'The server’s name',
		nameHelp: `Type ${s.label} to confirm`,
		button: 'Back up and change all',
		run: async (v) => {
			if (await app.act(s, action, { ...body, to: v.name }, 'every account was being changed. It may have worked')) {
				app.toast('good', 'Every account is being changed', 'A large server needs a few minutes.');
				done();
			}
		}
	});
}

export function toggle(s: Server, t: Toggle, c: { value: string; text: string }) {
	const run = async () => {
		if (await app.act(s, 'switch', { kind: t.name, value: c.value }, `“${t.title}” was being changed. It may have worked`)) app.toast('good', `${t.title}: ${c.text}`, 'It stays after a restart.');
	};
	app.ask({
		title: `${t.title}: ${c.text}?`,
		body: () => `${t.text}${t.test && c.value ? ` This is for tests and spoils real matches. It reaches ${s.players ? `all ${s.players} players here` : 'everybody who plays here'} until somebody turns it off.` : ' It counts for the whole server.'}`,
		danger: t.test && !!c.value,
		button: 'Change it',
		run
	});
}

export function clearSignIns(s: Server) {
	app.ask({
		title: 'Clear old sign-ins?',
		body: () => 'For when the server refuses new players because it remembers too many sign-ins. Nobody who is connected, or signed in during the last 10 minutes, is affected.',
		button: 'Clear them',
		run: async () => {
			if (await app.act(s, 'signins-clear', {}, 'old sign-ins were being cleared. It may have worked')) app.toast('good', 'Old sign-ins are cleared', '');
		}
	});
}

export function resetQueue(s: Server, q: Queue) {
	app.ask({
		title: `Give ${nameOf(q)} its own maps again?`,
		body: () => 'Every map that was switched on or off here goes back to how the game has it. The number of players stays.',
		button: 'Reset the maps',
		run: async () => {
			if (await app.act(s, 'queue-reset', { card: q.card }, `the maps of ${nameOf(q)} were being reset. It may have worked`, look)) app.toast('good', 'The maps are reset', `${nameOf(q)} plays its own maps again.`);
		}
	});
}

export function announce(s: Server, text: string, sent: () => void) {
	app.ask({
		title: `Send to ${count(s.players, 'player')}?`,
		body: () => 'They all see it in the game as one yellow line. It cannot be taken back.',
		button: 'Send',
		run: async () => {
			const res = await app.act(s, 'announce', { text }, 'the announcement was being sent. It may have worked', 'Ask in the game before you try again.');
			if (!res) return;
			sent();
			app.toast('good', 'The announcement is sent', `To ${count(res.result?.players ?? s.players, 'player')}.`);
		}
	});
}

export function chatWords(s: Server, action: 'chat-block' | 'chat-stars', value: string) {
	app.ask({
		title: 'Change the chat words?',
		text: {
			label: action === 'chat-block' ? 'Messages with these are not sent' : 'These are shown as stars',
			help: 'Put spaces or commas between the words. -word takes a word off the server’s own list.',
			value
		},
		button: 'Save words',
		run: async (v) => {
			if (await app.act(s, action, { value: v.text.trim().replace(/\s+/g, ' ') }, 'the chat words were being saved. It may have worked')) app.toast('good', 'The words are saved', 'They work from the next message on.');
		}
	});
}

export function create(s: Server) {
	app.ask({
		title: 'Create an account?',
		body: () => 'The player can sign in with it straight away. They do not need the invite code.',
		name: 'Name',
		nameHelp: '3 to 12 letters and digits, beginning with a letter',
		password: true,
		button: 'Create account',
		run: async (v) => {
			if (await app.act(s, 'create-account', { name: v.name, password: v.password }, `the account ${v.name} was being made. It may have worked`)) app.toast('good', `${v.name} is created`, 'They can sign in now.');
		}
	});
}

export function password(s: Server, account: string) {
	app.ask({
		title: `Set a new password for ${account}?`,
		body: () => 'The old password stops working. They are signed out if they are playing. Give them the new one yourself: nobody can see it afterwards.',
		password: true,
		button: 'Set password',
		run: async (v: Values) => {
			if (await app.act(s, 'password', { name: account, password: v.password }, `the password of ${account} was being set. It may have worked`)) app.toast('good', 'The new password is set', `${account} can sign in with it.`);
		}
	});
}

export function rename(s: Server, account: string) {
	app.ask({
		title: `Rename ${account}?`,
		body: () => 'Other players see the new name at once. The account still signs in with its old name.',
		name: 'New name',
		nameHelp: '3 to 12 letters and digits, beginning with a letter',
		button: 'Rename',
		run: async (v) => {
			if (await app.act(s, 'rename', { name: account, to: v.name }, `${account} was being renamed. It may have worked`)) app.toast('good', `${account} is now ${v.name}`, 'That is the name other players see.');
		}
	});
}

export function suspendRanked(s: Server, account: string) {
	const send = async (until: string) => {
		if (await app.act(s, 'comp-suspend', { name: account, until }, `${account} was being suspended from competitive play. It may have worked`)) app.toast('good', `${account} is suspended from competitive play`, 'They can still play everything else.');
	};
	app.ask({
		title: `Suspend ${account} from competitive play?`,
		body: () => 'They can still play everything else. A competitive match that they are in goes on to its end.',
		until: true,
		button: 'Suspend',
		other: {
			button: 'Until the season ends',
			run: () =>
				app.ask({
					title: `Keep ${account} out of competitive play for the season?`,
					body: () => 'It ends with this season, or when an admin lifts it.',
					button: 'Suspend for the season',
					danger: true,
					run: () => send('season')
				})
		},
		run: (v) => send(v.until)
	});
}

type Items = { hero: string; kind: string; on: boolean };

function items(s: Server, account: string, body: Items, done: (n: string) => string) {
	return async () => {
		const res = await app.act(s, 'items', { name: account, ...body }, `the items of ${account} were being changed. It may have worked`);
		if (res) app.toast('good', done(count(res.result?.changed ?? 0, 'item')), online(s, account) ? 'The server sent it to the player’s game.' : 'They see it when they next sign in.');
	};
}

export function unlockAll(s: Server, account: string, body: Items) {
	app.ask({
		title: `Unlock everything for ${account}?`,
		body: () => 'They get every cosmetic item in the game. Nothing keeps a list of what they had before, so this cannot be undone exactly.',
		button: 'Unlock everything',
		run: items(s, account, body, (n) => `${account} has ${n} more`)
	});
}

export function takeItems(s: Server, account: string, what: string, body: Items) {
	app.ask({
		title: `Take ${what} from ${account}?`,
		body: () => 'This also takes what they earned or bought, and it cannot be undone. Items that everybody starts with, or that come with their level, stay. Their game may show the others until they next sign in.',
		button: 'Take away',
		danger: true,
		run: items(s, account, body, (n) => `${account} has ${n} fewer`)
	});
}

export function gameAdmin(s: Server, a: Account) {
	app.ask({
		title: a.admin ? `Take the game admin rights of ${a.name}?` : `Make ${a.name} a game admin?`,
		body: () => (a.admin ? 'They can no longer use the admin chat commands inside the game.' : 'They can use the admin chat commands inside the game, and they never wait in the login queue. It gives them no access to this panel.'),
		button: a.admin ? 'Take rights' : 'Make game admin',
		run: async () => {
			if (await app.act(s, 'game-admin', { name: a.name, on: !a.admin }, `the rights of ${a.name} were being changed. It may have worked`)) app.toast('good', a.admin ? `${a.name} is no game admin now` : `${a.name} is a game admin`, 'It works straight away.');
		}
	});
}

/** others are the names that differ from this one only in capitals. */
export function remove(s: Server, account: string, others: string[], done: () => void) {
	app.ask({
		title: `Delete ${account}?`,
		body: () =>
			others.length
				? `Only the sign-in ${account}, with exactly these capitals, is deleted. ${others.join(' and ')} stays, and so does the profile, because the server takes them for one player. That player is signed out. This cannot be undone, except by restoring a backup, which takes the whole server back to that time.`
				: 'The account and its profile are erased for good: it can no longer sign in, it leaves every friends list, and its name becomes free for someone else. This cannot be undone, except by restoring a backup, which takes the whole server back to that time.',
		danger: true,
		button: `Delete ${account}`,
		run: async () => {
			if (await app.act(s, 'delete-account', { name: account }, `${account} was being deleted. It may have worked`, 'Look at the account list before you try again.')) {
				done();
				app.toast('good', `${account} is deleted`, others.length ? `${others.join(' and ')} stays.` : 'The name is free again.');
			}
		}
	});
}
