import { describe, it, expect } from 'vitest';
import { readdirSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { join } from 'node:path';

/**
 * TASK-5058: the web UI's own pages under /{username}/{workspace}/ are copied
 * into two lists that live outside this repo, so the native apps do not claim
 * them as item links, and into one in this repo, so the app banner does not
 * offer them:
 *
 * - Pad Cloud's apple-app-site-association excludes /{username}/{workspace}/<page>
 *   before it claims /{username}/{workspace}/{collection}?item=<ref>, and excludes
 *   /{username}/{workspace}/<page>/{anything} for pages with child routes before it
 *   claims every four-segment path.
 * - The Pad mobile apps' item-link parsers (ItemLink.swift, ItemLink.kt) and
 *   the Android manifest's API 35+ exclusions refuse the same third segments.
 * - This repo's internal/server/spa_app_banner.go (itemShapedPath) skips the
 *   Safari app banner on four-segment paths whose third segment is a page with
 *   child routes, the same set as PAGES_WITH_CHILD_ROUTES below.
 *
 * A page added here without updating all of them would be opened in the app,
 * or offered the app banner, though the app cannot show it. Only [collection]
 * reads ?item=, and only [collection]/[slug] is an item. This test fails whenever the set of page directories changes, so
 * the change is made in every place at once.
 */

const WORKSPACE_ROUTES = fileURLToPath(new URL('.', import.meta.url));

// Every static directory under [workspace]/: excluded at three segments.
const PAGES = [
	'activity',
	'conventions',
	'dashboard',
	'graph',
	'insights',
	'library',
	'playbooks',
	'roles',
	'settings',
	'starred',
	'tags'
];

// The ones with child routes: also excluded at four segments.
const PAGES_WITH_CHILD_ROUTES = ['insights', 'playbooks', 'tags'];

const UPDATE_HINT =
	'The page directories under web/src/routes/[username]/[workspace]/ changed. ' +
	"Update this list, Pad Cloud's well-known/apple-app-site-association " +
	"(the /*/*/<page> and /*/*/<page>/* exclusions), the Pad mobile apps' " +
	'item-link exclusions (ItemLink.swift, ItemLink.kt, the Android manifest), and, ' +
	'for pages with child routes, the third-segment exclusions in ' +
	'internal/server/spa_app_banner.go (itemShapedPath) together.';

function subdirs(dir: string): string[] {
	return readdirSync(dir, { withFileTypes: true })
		.filter((e) => e.isDirectory())
		.map((e) => e.name)
		.sort();
}

// Everything but [collection]: a route group "(name)" or an optional
// "[[param]]" lands here too and fails the first test.
const staticPages = () => subdirs(WORKSPACE_ROUTES).filter((d) => d !== '[collection]');

describe('workspace pages the native apps must not claim as item links', () => {
	it('the page directories match the app-link exclusion list', () => {
		expect(staticPages(), UPDATE_HINT).toEqual(PAGES);
	});

	it('the pages with child routes match the four-segment exclusion list', () => {
		const nested = staticPages().filter((d) => subdirs(join(WORKSPACE_ROUTES, d)).length > 0);
		expect(nested, UPDATE_HINT).toEqual(PAGES_WITH_CHILD_ROUTES);
	});

	it('only [collection] is a dynamic segment at this level', () => {
		expect(
			subdirs(WORKSPACE_ROUTES).filter((d) => d.startsWith('[')),
			UPDATE_HINT
		).toEqual(['[collection]']);
	});
});
