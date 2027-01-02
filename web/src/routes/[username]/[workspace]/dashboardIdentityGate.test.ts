// The workspace dashboard's identity gate (TASK-3097): its async units, tabled
// with the hash of the code each was reviewed on. `identityGateSuite` says
// what the gate refuses and why. `dashboardIdentityFence.test.ts` beside this
// keeps the site pins the gate does not cover (the sync listener, the
// scroll-restoration wiring), and `dashboardIdentityFence.svelte.test.ts` owns
// the semantics on a mount.
import { identityGateSuite } from '../../../test/identityGateSuite';

identityGateSuite({
	surface: '[workspace] dashboard',
	source: new URL('./+page.svelte', import.meta.url),
	table: {
		asyncFunctions: {
			reloadBoard: {
				reviewed: 'a61c44198540',
				why: 'the event reload (BUG-5631): its one await is load, which carries the fence; afterwards it writes nothing and only re-arms the timer when that refresh failed, the slug has not moved and the page is still mounted',
			},
			load: {
				reviewed: '222cf92db646',
				why: 'setCurrent and both fetches issued together at entry, under the identity captured there (TASK-2229); dashLoadSeq and identityHeld before every commit on both arms, notFoundSlug included (BUG-4472); the finally clears loading on the sequence alone, deliberately (#1378)',
			},
		},
		nested: [],
		markup: [],
		continuations: [
			{
				call: /^setInterval\($/,
				body: /load\(wsSlug, true\)/,
				in: 'onMount(…)',
				why: 'the 30s poll: calls load, which captures the identity at its own entry',
				reviewed: '3f4b4ad85be7',
			},
			{
				call: /^setTimeout\($/,
				body: /load\(wsSlug, true\)/,
				in: 'sseService.onItemEvent(…)',
				why: 'the live-onboarding reload (BUG-3447): a debounce an item or collection event re-arms until the board is known to be past onboarding; its body only calls load, which captures the identity at its own entry, and only for the workspace it was armed in',
				reviewed: '351aeb901150',
			},
			{
				call: /^setTimeout\($/,
				body: /reloadBoard\(armedFor\)/,
				in: 'scheduleBoardReload',
				why: 'the event reload timer (BUG-5631): records the reload time in plain variables and calls reloadBoard, only for the workspace it was armed in and only in a visible tab; load captures the identity at its own entry',
				reviewed: '38dd8804c9cb',
			},
		],
		helpers: {
			captureIdentity: '42da83decb43',
			identityHeld: '94361e20f138',
			pollTickWanted: '79e9cb7d0e0c',
			scheduleBoardReload: '92e49de26a60',
		},
		identifierCallbacks: [],
	},
	mutants: [
		{
			cls: 1,
			what: 'a commit between the answers and the identity check',
			old: '\t\t\t\tapi.collections.list(slug)\n\t\t\t]);\n',
			new: '\t\t\t\tapi.collections.list(slug)\n\t\t\t]);\n\t\t\tdashError = null;\n',
			names: 'load()',
		},
		{
			cls: 2,
			what: 'the poll callback becomes async',
			old: '\t\tpollTimer = setInterval(() => {\n',
			new: '\t\tpollTimer = setInterval(async () => {\n',
			names: 'the 30s poll',
		},
		{
			cls: 3,
			what: "the catch arm's check is dropped while the success arm keeps its own",
			old: '\t\t\t// commit, and it would be read by whoever is signed in now.\n\t\t\tif (seq !== dashLoadSeq || !identityHeld(epochAtEntry)) return;\n',
			new: '\t\t\t// commit, and it would be read by whoever is signed in now.\n',
			names: 'load()',
		},
		{
			cls: 4,
			what: 'identityHeld keeps its name and stops comparing',
			old: '\t\treturn authStore.identityEpoch === captured;\n',
			new: '\t\treturn authStore.identityEpoch === authStore.identityEpoch;\n',
			names: 'helper identityHeld()',
		},
		{
			cls: 5,
			what: "the success check's return is made conditional on something that never holds",
			old: '\t\t\tif (seq !== dashLoadSeq || !identityHeld(epochAtEntry)) return;\n\t\t\tdashboard = dash;\n',
			new: '\t\t\tif ((seq !== dashLoadSeq || !identityHeld(epochAtEntry)) && dash === null) return;\n\t\t\tdashboard = dash;\n',
			names: 'load()',
		},
	],
	control: { old: '<script lang="ts">\n', new: '<script lang="ts">\n\tconst controlUnused = 0;\n' },
});
