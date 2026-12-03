// A reactive stand-in for $app/state's `page`, for a test that has to move the
// route the way a link within it does.
//
// A plain object literal in a vi.mock factory is enough for a page that reads
// its params once. It hides a real bug, though: SvelteKit keeps a
// route's component when a link stays within the route and only updates
// `page`, so a test whose params can never change can never catch a page that
// stops following them. This one is $state, so setting `page.params.id`
// reaches the component the way a click on "More in …" does.

export const page = $state<{ params: Record<string, string> }>({ params: {} });
