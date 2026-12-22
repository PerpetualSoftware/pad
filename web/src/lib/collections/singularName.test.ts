import { describe, expect, it } from 'vitest';
import { singularCollectionName } from './singularName';

describe('singularCollectionName', () => {
	it.each([
		['Tasks', 'Task'],
		['Groceries', 'Grocery'],
		['Stories', 'Story'],
		['GROCERIES', 'GROCERY'],
		['Addresses', 'Address'],
		['Dishes', 'Dish'],
		['Branches', 'Branch'],
		['Boxes', 'Box'],
		['BOXES', 'BOX'],
		['Progress', 'Progress'],
		['Status', 'Status'],
		['Analysis', 'Analysis'],
		['OKRs', 'OKR'],
		['Feedback', 'Feedback'],
		['Movies', 'Movie'],
		['MOVIES', 'MOVIE'],
		['Cookies', 'Cookie'],
		['Caches', 'Cache'],
		['Menus', 'Menu'],
		['News', 'News'],
		['Series', 'Series'],
		['Species', 'Species'],
		['Home Movies', 'Home Movie'],
		['TV Series', 'TV Series'],
		['User Stories', 'User Story'],
		['Series Notes', 'Series Note'],
		['🚀 Launches', '🚀 Launch'],
		['🎬Movies', '🎬Movie'],
		['Задачи', 'Задачи'],
		['買い物', '買い物'],
		['S', 'S'],
		['s', 's'],
		['Team S', 'Team S'],
		['', '']
	])('%s: %s', (name, expected) => {
		expect(singularCollectionName(name)).toBe(expected);
	});
});
