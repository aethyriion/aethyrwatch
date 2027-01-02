// Opens every screen of the development panel in a headless browser, at a desktop's and a phone's size. It uses the main flows,
// takes a picture of each screen, and fails on a script error, on a refusal of the content policy and on common faults of access.
//
//   ./dev.sh                                         in one terminal
//   node ui/tests/screens.mjs /tmp/panel-screens     in another; CHROMIUM names the browser
//
// PART runs one of its parts alone: people, game, update, lost or states. Each works on a fresh panel, so ../screens.sh runs all
// of them at once, each with a panel of its own (DEV_SHIFT).
import { mkdirSync } from 'node:fs';
import { chromium } from 'playwright-core';

const shift = Number(process.env.DEV_SHIFT ?? 0);
const panel = `http://127.0.0.1:${8080 + shift}`;
const stage = `http://127.0.0.1:${8081 + shift}`;
const part = (name) => !process.env.PART || process.env.PART === name;
const out = process.argv[2] ?? '/tmp/panel-screens';
mkdirSync(out, { recursive: true });
const problems = [];
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM ?? 'chromium', headless: true });
const wait = (ms) => new Promise((done) => setTimeout(done, ms));

async function scene(name) {
	const res = await fetch(`${stage}/scene/${name}`, { method: 'POST' });
	if (!res.ok) throw new Error(`scene ${name}: ${await res.text()}`);
	await wait(2500);
}

async function signIn(who, width, height) {
	const context = await browser.newContext({ viewport: { width, height }, reducedMotion: 'reduce', permissions: ['clipboard-write'] });
	const page = await context.newPage();
	const where = `${who} ${width}`;
	page.on('console', (m) => m.type() === 'error' && !/WebSocket connection|401|409|400/.test(m.text()) && !m.location().url.startsWith(stage) && problems.push(`${where}: ${m.text()}`));
	page.on('pageerror', (e) => problems.push(`${where}: ${e}`));
	await page.goto(panel);
	await page.getByRole('link', { name: who }).click();
	await page.getByRole('heading', { level: 1 }).waitFor();
	return page;
}

// audit looks for what a person with a keyboard, a screen reader or weak sight would trip over.
function audit() {
	const found = [];
	const seen = (el) => el.checkVisibility({ opacityProperty: true, visibilityProperty: true }) && !el.closest('.sr, .skip, [aria-hidden=true]');
	const top = document.querySelector('dialog[open]') ?? document.body;
	const rgb = (text) => {
		const n = text.match(/[\d.]+/g).map(Number);
		return [n[0], n[1], n[2], n[3] ?? 1];
	};
	const over = (a, b) => [0, 1, 2].map((i) => a[i] * a[3] + b[i] * (1 - a[3]));
	const light = (c) => {
		const [r, g, b] = c.map((v) => ((v /= 255) <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
		return 0.2126 * r + 0.7152 * g + 0.0722 * b;
	};
	for (const el of top.querySelectorAll('*')) {
		if (!seen(el)) continue;
		const own = [...el.childNodes].some((n) => n.nodeType === 3 && n.textContent.trim());
		if (own) {
			const layers = [];
			for (let e = el; e; e = e.parentElement) layers.unshift(rgb(getComputedStyle(e).backgroundColor));
			// The brightest that the glow behind the page gets.
			let back = [36, 18, 34];
			for (const l of layers) back = over(l, back);
			const front = over(rgb(getComputedStyle(el).color), back);
			const [a, b] = [light(front), light(back)].sort((x, y) => y - x);
			const ratio = (a + 0.05) / (b + 0.05);
			if (ratio < 4.5 && !el.closest(':disabled')) found.push(`contrast ${ratio.toFixed(2)}: ${el.textContent.trim().slice(0, 40)}`);
		}
		if (el.matches('button, a[href], input, select, textarea')) {
			const box = el.getBoundingClientRect();
			if (box.height < 24 && !el.closest('p, nav[aria-label="Where this page is"]')) found.push(`only ${box.height.toFixed(0)} px high: ${el.textContent.trim().slice(0, 40)}`);
			const name = el.getAttribute('aria-label') || el.getAttribute('aria-labelledby') || el.textContent.trim() || el.querySelector('img')?.alt || el.labels?.length;
			if (!name) found.push(`no name: ${el.outerHTML.slice(0, 80)}`);
		}
	}
	if (document.documentElement.scrollWidth > innerWidth) found.push(`the page is ${document.documentElement.scrollWidth} px wide`);
	const ids = [...document.querySelectorAll('[id]')].map((e) => e.id);
	if (new Set(ids).size !== ids.length) found.push('an id is used twice');
	return found;
}

async function shot(page, name, full = false) {
	await page.evaluate(() => document.fonts.ready);
	await wait(150);
	for (const p of await page.evaluate(audit)) problems.push(`${name}: ${p}`);
	await page.screenshot({ path: `${out}/${name}.png`, fullPage: full });
}

async function go(page, path) {
	// A link inside the app, so that the live connection stays.
	await page.goto(panel + path);
	await page.getByRole('heading', { level: 1 }).waitFor();
	await wait(700);
}

const button = (page, name, exact = true) => page.getByRole('button', { name, exact });
const expect = async (page, text) => {
	try {
		await page.getByText(text).first().waitFor({ timeout: 25_000 });
	} catch {
		problems.push(`did not see "${text}" on ${page.url()}`);
		await page.screenshot({ path: `${out}/missing-${problems.length}.png` });
	}
};

const desk = await signIn('mira', 1440, 900);
const hand = await signIn('mira', 390, 844);
const mod = await signIn('ivo', 1440, 900);
const modHand = await signIn('ivo', 390, 844);
// A server's address has its ID, which the panel makes up.
const chicago = await desk.getByRole('link', { name: 'Chicago', exact: true }).getAttribute('href');

try {
	if (part('people')) {
		// The guest is in neither group.
		const guest = await (await browser.newContext()).newPage();
		await guest.goto(panel);
		await guest.getByRole('link', { name: 'guest' }).click();
		await expect(guest, 'This account cannot use the panel');
		await guest.screenshot({ path: `${out}/refused.png` });

		// Everything that only looks.
		await wait(2500);
		await shot(desk, 'd01-servers');
		await shot(hand, 'p01-servers', true);
		for (const [path, name] of [[chicago, '03-detail'], ['/players', '05-players'], ['/matches', '07-matches'], ['/accounts', '09-accounts'], [`${chicago}/game`, '13-game'], [`${chicago}/settings`, '10-settings'], ['/audit', '11-audit']]) {
			await go(desk, path);
			await shot(desk, `d${name}`, true);
			await go(hand, path);
			await shot(hand, `p${name}`, true);
		}
		await go(hand, '/more');
		await shot(hand, 'p12-more');

		// The moderator, who has none of the admins' pages.
		await shot(mod, 'd14-moderator');
		await shot(modHand, 'p14-moderator', true);
		for (const path of [`${chicago}/game`, `${chicago}/settings`, '/audit']) {
			await go(mod, path);
			await expect(mod, 'Only an admin can see');
		}
		await go(mod, chicago);
		await shot(mod, 'd14-moderator-detail');

		// Kick with the keyboard alone: the focus stays in the dialog and comes back.
		await go(mod, '/players');
		await button(mod, 'Kick kesk#1100').focus();
		await mod.keyboard.press('Enter');
		await expect(mod, 'They are signed out now and leave Match');
		await shot(mod, 'd06-kick');
		await mod.keyboard.press('Escape');
		if (!(await button(mod, 'Kick kesk#1100').evaluate((e) => e === document.activeElement))) problems.push('the focus did not come back after a dialog');
		await button(mod, 'Kick kesk#1100').click();
		await button(mod, 'Kick kesk').click();
		await expect(mod, 'kesk was kicked');
		await shot(mod, 'd06-kicked');

		await button(mod, 'Silence orrin#1137').click();
		await button(mod, 'Other').click();
		await mod.getByLabel('Time').fill('soon');
		await button(mod, 'Silence orrin').click();
		await expect(mod, 'The time must look like');
		await shot(mod, 'd06-silence-error');
		await button(mod, '7 days').click();
		await button(mod, 'Silence orrin').click();
		await expect(mod, 'orrin is silenced');

		await go(desk, '/players');
		await button(desk, 'Ban orrin#1137').click();
		await desk.getByLabel('Reason').fill('Aim assistance, three reports');
		await shot(desk, 'd06-ban');
		await button(desk, 'Ban orrin').click();
		await expect(desk, 'orrin is banned');
		await go(hand, '/players');
		await hand.getByRole('button', { name: /^Actions for tamsin/ }).click();
		await shot(hand, 'p05b-actions');
		await button(hand, 'Suspend').click();
		await shot(hand, 'p06-suspend');
		await button(hand, 'Cancel').click();

		// One match, and its tools.
		await go(desk, '/matches');
		await desk.getByRole('link', { name: 'Match 1', exact: true }).click();
		await expect(desk, 'and can spoil it');
		await shot(desk, 'd08-match');
		await button(desk, 'Show the tools', false).click();
		await desk.getByLabel('New bot next to', { exact: false }).selectOption('Hero A');
		await button(desk, 'Add bot').click();
		await expect(desk, 'A bot is added');
		await button(desk, 'Hurt to half').click();
		await expect(desk, 'Bot 1 has half its health');
		await desk.getByLabel('Place, to move or look to').selectOption({ label: 'Where Bot 1 is' });
		await button(desk, 'Move them there').click();
		await expect(desk, 'is moved');
		await shot(desk, 'd08-tools', true);
		await button(desk, 'Remove all bots', false).click();
		await expect(desk, 'are gone');
		await go(hand, '/matches');
		await hand.getByRole('link', { name: 'Match 1', exact: true }).click();
		await button(hand, 'Show the tools', false).click();
		await wait(500);
		await shot(hand, 'p08-tools', true);
		await go(mod, '/matches');
		await mod.getByRole('link', { name: 'Match 1', exact: true }).click();
		await expect(mod, 'Team 2');
		if (await mod.getByText('Match tools').count()) problems.push('a moderator sees the match tools');

		// End a match.
		await go(desk, '/matches');
		await button(desk, 'End match Match 3').click();
		await shot(desk, 'd08-end');
		await button(desk, 'End Match 3').click();
		await expect(desk, 'Match 3 was ended');
		await go(hand, '/matches');
		await button(hand, 'End Match 1').click();
		await shot(hand, 'p08-end');
		await button(hand, 'Cancel').click();

		// Accounts.
		await go(desk, '/accounts');
		await button(desk, 'Suspended 2', false).click();
		await button(desk, 'Manage dorn').click();
		await shot(desk, 'd09-drawer');
		await button(desk, 'Lift suspension').click();
		await button(desk, 'Lift suspension').last().click();
		await expect(desk, 'The suspension is lifted');
		await desk.keyboard.press('Escape');
		await button(desk, 'Create account').click();
		await desk.getByLabel('Name').fill('newplayer');
		await desk.getByLabel('Password').fill('correct horse battery');
		await shot(desk, 'd09-create');
		await button(desk, 'Create account').last().click();
		await expect(desk, 'newplayer is created');
		// Two accounts whose names differ only in capitals.
		await desk.getByRole('button', { name: /^All/ }).click();
		await desk.getByLabel('Find an account').fill('WREN');
		await expect(desk, 'Same player as wren');
		await expect(desk, 'Same player as Wren');
		await shot(desk, 'd09-alike');
		await button(desk, 'Manage Wren').click();
		await shot(desk, 'd09-alike-drawer');
		await button(desk, 'Delete account').click();
		await expect(desk, 'Only the sign-in Wren, with exactly these capitals, is deleted');
		await shot(desk, 'd09-alike-delete');
		await button(desk, 'Delete Wren').click();
		await expect(desk, 'Wren is deleted');
		await button(desk, 'Manage wren').click();
		await button(desk, 'Delete account').click();
		await expect(desk, 'This cannot be undone, except by restoring a backup');
		await shot(desk, 'd09-delete');
		await desk.keyboard.press('Escape');
		await desk.keyboard.press('Escape');
		await go(hand, '/accounts');
		await button(hand, 'Manage bracken').click();
		await shot(hand, 'p09-drawer');
		await button(hand, 'Open').click();
		await expect(hand, 'Bar one more address');
		await shot(hand, 'p09-more', true);
		await hand.keyboard.press('Escape');
		await hand.keyboard.press('Escape');

		// What else there is for one player.
		await go(desk, '/accounts');
		await desk.getByLabel('Find an account').fill('pike');
		await button(desk, 'Manage pike').click();
		await button(desk, 'Open').click();
		await expect(desk, 'gorse, until');
		await shot(desk, 'd09-more');
		await desk.getByLabel('Text').fill('Please mind your words');
		await button(desk, 'Send').click();
		await expect(desk, 'Sent to pike');
		await button(desk, 'Send letter').click();
		await expect(desk, 'pike gets the letter');
		await button(desk, 'End avoiding gorse').click();
		await expect(desk, 'pike no longer avoids gorse');
		await desk.getByLabel('Side they play').selectOption('attack');
		await button(desk, 'Set side').click();
		await expect(desk, 'The side is set');
		await desk.getByLabel('Hero', { exact: true }).selectOption('Hero A');
		await button(desk, 'No. 2, Rare').click();
		await expect(desk, 'pike has No. 2');
		await wait(500);
		if ((await button(desk, 'No. 2, Rare').getAttribute('aria-pressed')) !== 'true') problems.push('an item that was given is not shown as owned');
		await shot(desk, 'd09-more-items');
		await button(desk, 'Try out a ban').click();
		await shot(desk, 'd09-test-ban');
		await button(desk, 'Cancel').click();
		await button(desk, 'Ban with addresses').click();
		await expect(desk, 'neither can anybody else');
		await shot(desk, 'd09-ban-addresses');
		await button(desk, 'Cancel').click();
		await go(mod, '/accounts');
		await button(mod, 'Manage pike').click();
		await button(mod, 'Open').click();
		await expect(mod, 'fenwick, until');
		if (await mod.getByText('Single items').count()) problems.push('a moderator sees what only an admin can do');
		await shot(mod, 'd14-moderator-more');
		await go(mod, '/players');
		await mod.getByRole('button', { name: /^Likely cheaters/ }).click();
		await expect(mod, 'no mouse makes');
		await shot(mod, 'd05-suspects', true);

		// A profile.
		await go(desk, '/accounts');
		await button(desk, 'Manage dorn').click();
		await button(desk, 'Edit').click();
		await desk.getByLabel('Level', { exact: true }).waitFor();
		await shot(desk, 'd09-profile');
		await desk.getByLabel('Level', { exact: true }).fill('50');
		await button(desk, 'Save level').click();
		await expect(desk, 'dorn has a new level');
		await desk.getByLabel('Open queue SR').fill('3100');
		await button(desk, 'Save ranks').click();
		await expect(desk, 'dorn has a new rank');
		await desk.getByLabel('How many').fill('5');
		await button(desk, 'Give boxes').click();
		await expect(desk, 'dorn has 5 loot boxes more');
		await expect(desk, 'They have 8 standard');
		await desk.getByLabel('Hero', { exact: true }).selectOption('Training Bot (A02)');
		await expect(desk, 'This is for every item of Training Bot (A02)');
		await desk.getByLabel('Hero', { exact: true }).selectOption('');
		await button(desk, 'Take away').click();
		await expect(desk, 'Take every item from dorn?');
		await shot(desk, 'd09-profile-take');
		await button(desk, 'Take away').last().click();
		await expect(desk, 'dorn has 40 items fewer');
		await button(desk, 'Suspend from competitive').click();
		await shot(desk, 'd09-profile-suspend');
		await button(desk, 'Until the season ends').click();
		await button(desk, 'Suspend for the season').click();
		await expect(desk, 'dorn is suspended from competitive play');
		if ((await desk.getByLabel('Level', { exact: true }).inputValue()) !== '50') problems.push('the new level is not shown');
		if ((await desk.getByLabel('Open queue SR').inputValue()) !== '3100') problems.push('the new rank is not shown');
		await desk.keyboard.press('Escape');
		await desk.keyboard.press('Escape');
		await go(hand, '/accounts');
		await button(hand, 'Manage bracken').click();
		await button(hand, 'Edit').click();
		await hand.getByLabel('Level', { exact: true }).waitFor();
		await shot(hand, 'p09-profile');
		await hand.keyboard.press('Escape');
		await hand.keyboard.press('Escape');
	}

	if (part('game')) {
		// The game's rules: two players are enough, one queue has its own number, and one map is played everywhere.
		await go(desk, `${chicago}/game`);
		await button(desk, '2').click();
		await expect(desk, 'all players together, not per team');
		await shot(desk, 'd13-two');
		await button(desk, 'Save').last().click();
		await expect(desk, 'Matches start with 2 players');
		await expect(desk, '2 players, as the server');
		await expect(desk, 'This season');
		await desk.getByLabel('Find a queue').fill('brawl');
		await expect(desk, 'During Event A');
		await desk.getByLabel('Find a queue').fill('');
		await button(desk, 'Change Duel').click();
		await expect(desk, 'Full teams are 2');
		await button(desk, 'Map A').click();
		await wait(800);
		if ((await button(desk, 'Map A').getAttribute('aria-pressed')) !== 'false') problems.push('a map was not switched off');
		await shot(desk, 'd13-queue');
		await desk.getByLabel('Players who start a match').last().fill('1');
		await button(desk, 'Save').last().click();
		await wait(800);
		await button(desk, 'Close').click();
		await expect(desk, 'Duel has its own number');
		await button(desk, 'Reset maps of Duel').click();
		await button(desk, 'Reset the maps').click();
		await expect(desk, 'The maps are reset');
		await desk.getByLabel('Map', { exact: true }).selectOption({ label: 'Map H' });
		await button(desk, 'Force this map').click();
		await button(desk, 'Force this map').last().click();
		await expect(desk, 'Every queue plays Map H');
		await shot(desk, 'd13-changed', true);
		await go(hand, `${chicago}/game`);
		await button(hand, 'Change Casual').click();
		await expect(hand, 'Mode 2');
		await shot(hand, 'p13-queue');
		await button(hand, 'Close').click();
		await shot(hand, 'p13-changed', true);
		await go(desk, `${chicago}/game/arcade`);
		await desk.getByLabel('Group for slot 3').selectOption({ label: 'Duel' });
		await button(desk, 'Put it into slot 3').click();
		await button(desk, 'Put it there').click();
		await expect(desk, 'The Arcade is changed');
		await expect(desk, '3. Duel');
		await shot(desk, 'd13-arcade', true);
		await go(hand, `${chicago}/game/arcade`);
		await shot(hand, 'p13-arcade', true);
		await go(desk, `${chicago}/game/season`);
		await button(desk, '30').click();
		await shot(desk, 'd13-season');
		await button(desk, 'Play season 30').click();
		await expect(desk, 'Season 30 runs');
		await go(hand, `${chicago}/game/season`);
		await shot(hand, 'p13-season');
		await go(desk, `${chicago}/game/rewards`);
		await button(desk, '2 ×').click();
		await expect(desk, 'XP is 2 times the usual');
		await desk.getByLabel('Code', { exact: true }).fill('welcome');
		await desk.getByLabel('Credits').fill('300');
		await desk.getByRole('spinbutton', { name: 'Loot boxes' }).fill('2');
		await button(desk, 'Make the code').click();
		await expect(desk, 'WELCOME is ready');
		await button(desk, 'End OLD-CODE').click();
		await button(desk, 'End it').click();
		await expect(desk, 'OLD-CODE has ended');
		await shot(desk, 'd13-rewards', true);
		await go(hand, `${chicago}/game/rewards`);
		await shot(hand, 'p13-rewards', true);
		await go(desk, `${chicago}/game/changes`);
		await expect(desk, 'Arcade slot 3');
		await shot(desk, 'd13-changes', true);
		await go(hand, `${chicago}/game/changes`);
		await shot(hand, 'p13-changes', true);

		// Switches, and a change of every account.
		await go(desk, `${chicago}/game/advanced`);
		await desk.getByRole('group', { name: 'Players cannot be hurt' }).getByRole('button', { name: 'On' }).click();
		await expect(desk, 'spoils real matches');
		await shot(desk, 'd13-switch');
		await button(desk, 'Change it').click();
		await expect(desk, 'A test is on');
		await desk.getByLabel('Level of everybody').fill('25');
		await button(desk, 'Set every level').click();
		await desk.getByLabel('The server’s name').fill('tokyo');
		await button(desk, 'Back up and change all').click();
		await expect(desk, /type the server's name/i);
		await shot(desk, 'd13-everybody');
		await desk.getByLabel('The server’s name').fill('Chicago');
		await button(desk, 'Back up and change all').click();
		await expect(desk, 'Every account is being changed');
		await shot(desk, 'd13-advanced', true);
		await go(hand, `${chicago}/game/advanced`);
		await shot(hand, 'p13-advanced', true);
		await go(desk, chicago);
		await expect(desk, 'Players cannot be hurt');
		await shot(desk, 'd03-test-on');
		await go(desk, '/audit/game');
		await expect(desk, 'chat admin halden');
		if ((await desk.content()).includes('otter')) problems.push('the game server’s log shows the invite code');
		await shot(desk, 'd11-game', true);
		await go(hand, '/audit/game');
		await shot(hand, 'p11-game', true);

		// Settings.
		await go(desk, `${chicago}/settings`);
		let reads = 0;
		desk.on('request', (r) => r.url().endsWith('/settings') && r.resourceType() === 'fetch' && reads++);
		await button(desk, 'Reveal').click();
		await wait(500);
		await fetch(`${stage}/scene/launcher`, { method: 'POST' }); // something else changes: the code stays
		await go(mod, '/players');
		await button(mod, 'Kick tamsin#1174').click();
		await button(mod, 'Kick tamsin').click();
		await wait(3000);
		if ((await desk.getByLabel('Invite code').inputValue()) !== 'magenta-otter-42') problems.push('the invite code was not shown');
		if (reads > 2) problems.push(`the settings were read ${reads} times in a few seconds`);
		await shot(desk, 'd10-revealed');
		await desk.getByLabel('Sign-in limit').fill('20');
		await button(desk, 'Save limit').click();
		await expect(desk, 'nobody new gets in until fewer than 20 are left');
		await shot(desk, 'd10-limit');
		await button(desk, 'Cancel').click();
		await button(desk, 'Event A').click();
		await button(desk, 'Turn on').click();
		await expect(desk, 'Event A is on');
		await desk.getByRole('textbox', { name: 'Announcement' }).fill('Ranked is back on. Tell us in Discord if something feels off.');
		await button(desk, 'Send to', false).click();
		await button(desk, 'Send').click();
		await expect(desk, 'The announcement is sent');
		await desk.getByRole('button', { name: /not sent/ }).click();
		await shot(desk, 'd10-words');
		await button(desk, 'Cancel').click();
		// A new name changes what people see, and not the address.
		await desk.getByLabel('Name that people see').fill('Chicago East');
		await button(desk, 'Save name').click();
		await expect(desk, 'It is called Chicago East now');
		await go(desk, '/');
		if ((await desk.getByRole('link', { name: 'Chicago East', exact: true }).getAttribute('href')) !== chicago) problems.push('the address of a server changed with its name');
		await go(desk, `${chicago}/settings`);
		await desk.getByLabel('Name that people see').fill('Chicago');
		await button(desk, 'Save name').click();
		await expect(desk, 'It is called Chicago now');
		await button(desk, 'Change whether Chicago is a test server').click();
		await shot(desk, 'd10-test-server');
		await button(desk, 'Cancel').click();

		// Another server, before its agent connects.
		await go(desk, '/');
		await button(desk, 'Add a server').click();
		await desk.getByLabel('Name in OTF').fill('test');
		await desk.getByLabel('Name that people see').fill('Test');
		await desk.getByRole('checkbox').check();
		await shot(desk, 'd10-add');
		await button(desk, 'Make token').click();
		await expect(desk, 'It is shown this once');
		await button(desk, 'I have it').click();
		await expect(desk, 'test, never connected');
		await shot(desk, 'd01-added', true);
		await go(hand, '/');
		await shot(hand, 'p01-added', true);
		await desk.getByRole('link', { name: 'Settings of Test' }).click();
		await expect(desk, 'Test has never connected');
		await expect(desk, 'Yes: no alerts');
		await shot(desk, 'd10-never-connected');
		await go(desk, '/servers/nowhere/settings');
		await expect(desk, 'No such server');

		// The audit log has all of it, and is whole.
		await go(desk, '/audit');
		await expect(desk, 'Showed the invite code');
		await button(desk, 'Check for tampering').click();
		await expect(desk, 'Nothing was changed');
		await shot(desk, 'd11-checked');
		if ((await desk.content()).includes('magenta-otter')) problems.push('the invite code is in the audit log');
	}

	if (part('update')) {
		// The update's summary, in its three forms.
		await go(desk, chicago);
		await go(hand, chicago);
		for (const [name, file] of [['launcher', '15b-launcher'], ['blocked', '15c-blocked'], ['fresh', '15-summary']]) {
			await scene(name);
			await desk.request.post(`${panel}/api/images/look`, { headers: { Origin: panel, 'X-CSRF-Token': (await (await desk.request.get(`${panel}/api/me`)).json()).csrf }, data: {} });
			await wait(1500);
			await button(desk, 'Update').click();
			await shot(desk, `d${file}`);
			await button(hand, 'Update to', false).click();
			await shot(hand, `p${file}`);
			if (name === 'launcher') {
				if (await button(desk, 'Continue').isEnabled()) problems.push('an update that needs a new launcher can go on without the tick');
				await desk.getByRole('checkbox').check();
				if (!(await button(desk, 'Continue').isEnabled())) problems.push('the tick does not allow the update');
				await shot(desk, `d${file}-ticked`);
			}
			await desk.keyboard.press('Escape');
			await hand.keyboard.press('Escape');
		}

		// Restart: the dialog, and its second way.
		await button(desk, 'Restart').click();
		await shot(desk, 'd16-restart');
		await button(desk, 'Restart now…').click();
		await shot(desk, 'd16-restart-now');
		await button(desk, 'Cancel').click();
		await button(desk, 'Back up').click();
		await expect(desk, 'Backup stored');

		// An update that waits, and is cancelled.
		await scene('stuck');
		await button(desk, 'Update').click();
		await button(desk, 'Continue').click();
		await shot(desk, 'd12-confirm');
		await button(desk, 'Update').last().click();
		await expect(desk, 'An update is running');
		await go(desk, `${chicago}/update`);
		await go(hand, `${chicago}/update`);
		await expect(desk, /(\d) of \1 matches left/);
		await shot(desk, 'd12-update');
		await shot(hand, 'p12-update', true);
		await go(mod, '/');
		await shot(mod, 'd12-moderator');
		await button(desk, 'Cancel update').click();
		await button(desk, 'Cancel the update').click();
		await expect(desk, 'The update was cancelled');
		await expect(desk, 'Cancelled. The matches go on.');
		await shot(desk, 'd12-cancelled');

		// One that does not hold, and one that does.
		await scene('fresh');
		await scene('unwell');
		for (const [file, text] of [['13-rolled', 'The update did not hold'], ['13-done', 'The update is finished']]) {
			await go(desk, chicago);
			await button(desk, 'Update').click();
			await button(desk, 'Continue').click();
			await button(desk, 'Update').last().click();
			await expect(desk, 'An update is running');
			await go(desk, `${chicago}/update`);
			await desk.getByText(text).first().waitFor({ timeout: 90_000 });
			await shot(desk, `d${file}`);
			if (file === '13-rolled') {
				await go(hand, `${chicago}/update`);
				await shot(hand, 'p13-rolled', true);
				await button(desk, 'Open the server log').click();
				await expect(desk, 'the data pack cannot be read');
				await shot(desk, 'd13-log');
			}
		}
		await go(desk, chicago);
		await shot(desk, 'd03-updated');
	}

	if (part('lost')) {
		// An update that fails together with its rollback, and the way back.
		await scene('fresh');
		await scene('lost');
		await go(desk, chicago);
		await button(desk, 'Update').click();
		await button(desk, 'Continue').click();
		await button(desk, 'Update').last().click();
		await desk.getByText('The update and the rollback both failed').first().waitFor({ timeout: 90_000 });
		await expect(desk, 'The newest version, b7d03e1, is one that failed here');
		await shot(desk, 'd18-lost');
		await go(hand, chicago);
		await shot(hand, 'p18-lost', true);
		await go(desk, `${chicago}/update`);
		await expect(desk, 'Could not put a41f2c9 back');
		await shot(desk, 'd18-lost-steps');
		await button(desk, 'Go back to the previous version').click();
		await shot(desk, 'd18-back');
		await button(desk, 'Go back').click();
		await desk.getByText('The update is finished').first().waitFor({ timeout: 90_000 });
		await go(desk, chicago);
		await expect(desk, 'Went back to a41f2c9');
		await button(desk, 'Update').click();
		await expect(desk, 'This version failed on Chicago before');
		await shot(desk, 'd18-again');
		await button(desk, 'Not now').click();
		await go(hand, `${chicago}/settings`);
		await button(hand, 'Hide Chicago on the public page').click();
		await expect(hand, 'Not on the public page');
		await shot(hand, 'p18-public', true);
		await go(desk, `${chicago}/settings`);
		await button(desk, 'Show Chicago on the public page').click();
		await expect(desk, 'Everybody sees whether it runs');
		await shot(desk, 'd18-public', true);
	}

	if (part('states')) {
		// The rarer states.
		await scene('fresh');
		await scene('no-invite');
		await go(desk, `${chicago}/settings`);
		await expect(desk, 'No invite code is set');
		await shot(desk, 'd17-no-invite', true);
		await scene('private');
		await go(desk, '/');
		await expect(desk, 'The panel cannot look for new versions');
		await shot(desk, 'd01-private');
		await scene('old-backup');
		await go(desk, chicago);
		await expect(desk, 'The last stored backup is 38 hours old');
		await shot(desk, 'd17-old-backup');
		await scene('newer');
		await expect(desk, 'This agent is newer than the panel');
		await shot(desk, 'd17-newer');
		await scene('busy');
		await wait(2000);
		await shot(desk, 'd03b-200');
		await scene('offline');
		await go(hand, chicago);
		await shot(desk, 'd04-offline');
		await shot(hand, 'p04-offline', true);
		await go(desk, '/players');
		await shot(desk, 'd04-players');

		await scene('fresh');
		await scene('three');
		await wait(3000);
		await go(desk, '/');
		await go(hand, '/');
		await shot(desk, 'd02-three');
		await shot(hand, 'p02-three', true);
		await go(desk, '/players');
		await shot(desk, 'd02-players');

		// The game's rules are of one server alone: what changes on one stays as it was on the others.
		const address = async (label) => `/servers/${(await desk.evaluate(async () => (await (await fetch('/api/tokens')).json()).tokens)).find((v) => v.label === label).id}`;
		const frankfurt = await address('Frankfurt');
		const full = async (path) => {
			await go(desk, `${path}/game`);
			return button(desk, 'Full teams').getAttribute('aria-pressed');
		};
		for (const path of [chicago, frankfurt]) if ((await full(path)) !== 'true') problems.push(`${path} does not start with full teams`);
		await go(desk, `${chicago}/game`);
		await button(desk, '4').click();
		await button(desk, 'Save').last().click();
		await expect(desk, 'Matches start with 4 players');
		if ((await full(chicago)) !== 'false') problems.push('the change did not reach its server');
		if ((await full(frankfurt)) !== 'true') problems.push('a change on one server reached another one too');
		await shot(desk, 'd02-game-of-another');
		await go(desk, `${await address('Singapore')}/game`);
		await shot(desk, 'd02-game-offline');

		// Sizes between the two.
		await go(desk, '/');
		for (const width of [820, 1000, 1200, 1920]) {
			await desk.setViewportSize({ width, height: 900 });
			for (const path of ['/', chicago, '/players', `${chicago}/game`, `${chicago}/game/arcade`, `${chicago}/game/rewards`, `${chicago}/settings`]) {
				await go(desk, path);
				await shot(desk, `w${width}${path.replace(chicago, '/server').replace(/\//g, '-')}`);
			}
		}
		await desk.setViewportSize({ width: 1440, height: 900 });
		await button(desk, 'Sign out').click();
		await expect(desk, 'Signed out');
		await desk.goto(panel);
		await expect(desk, 'Development sign-in');
	}
} catch (e) {
	problems.push(String(e.stack));
	for (const [n, p] of Object.entries({ desk, hand, mod })) await p.screenshot({ path: `${out}/stopped-${n}.png` });
}
await browser.close();
for (const p of new Set(problems)) console.log(p);
console.log(problems.length ? `${new Set(problems).size} problems` : 'no problem found');
process.exit(problems.length ? 1 : 0);
