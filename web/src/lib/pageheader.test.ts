import { render, screen } from '@testing-library/svelte';
import { createRawSnippet } from 'svelte';
import { describe, expect, it } from 'vitest';

import PageHeader from './PageHeader.svelte';

const text = (s: string) => createRawSnippet(() => ({ render: () => `<span>${s}</span>` }));

describe('the page header', () => {
	it('names the page, says what it is for, and leads back up', () => {
		render(PageHeader, {
			title: 'Resolved',
			count: '12 waiting',
			back: { href: '/review', label: 'Review' },
			children: text('Alerts that have left the queue.')
		});
		expect(screen.getByRole('heading', { level: 1, name: 'Resolved' })).toBeInTheDocument();
		expect(screen.getByText('12 waiting')).toBeInTheDocument();
		expect(screen.getByText('Alerts that have left the queue.')).toBeInTheDocument();
		expect(screen.getByRole('link', { name: '← Review' })).toHaveAttribute('href', '/review');
	});

	// Nothing drawn for what the page did not give: no empty lede paragraph
	// holding a gap open under the title, and no link to nowhere.
	it('leaves out the parts a page does not have', () => {
		const { container } = render(PageHeader, { title: 'Settings' });
		expect(container.querySelector('.fs-lede')).toBeNull();
		expect(screen.queryByRole('link')).not.toBeInTheDocument();
	});

	// A page the navbar names keeps its <h1> for a screen reader, and gives
	// up the lines it took on screen.
	it('keeps a page the navbar names out of sight but in the outline', () => {
		const { container } = render(PageHeader, { title: 'Library', inNavbar: true });
		expect(screen.getByRole('heading', { level: 1, name: 'Library' })).toHaveClass('fs-sr');
		expect(container.querySelector('header')).toBeNull();
	});

	it('still says what a page the navbar names is for', () => {
		const { container } = render(PageHeader, {
			title: 'Catalogue',
			inNavbar: true,
			count: '340 authors',
			children: text('Every author you follow.')
		});
		expect(screen.getByRole('heading', { level: 1, name: 'Catalogue' })).toHaveClass('fs-sr');
		expect(screen.getByText('340 authors')).toBeVisible();
		expect(container.querySelector('.fs-lede')).toHaveTextContent('Every author you follow.');
	});
});
