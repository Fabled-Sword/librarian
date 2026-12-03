// jest-dom's matchers, declared where the typechecker can see them.
//
// WHY THIS FILE EXISTS. `vitest.setup.ts` already imports
// `@testing-library/jest-dom/vitest`, so `toBeInTheDocument` and its siblings
// work at RUN TIME. They were invisible to `svelte-check` for a different
// reason: SvelteKit's generated `.svelte-kit/tsconfig.json` includes
// `../src/**`, `../test/**`, `../tests/**` and `../vite.config.ts` — and
// nothing else. `vitest.setup.ts` sits at the web root, outside every one of
// those, so the module augmentation it pulls in never entered the program.
// Turning the check on found 243 phantom errors for that one reason.
//
// A `.d.ts` UNDER src/ rather than an edit to tsconfig's `include`: overriding
// `include` in a tsconfig that `extends` another REPLACES the inherited array
// rather than adding to it, so listing the setup file would silently drop
// `ambient.d.ts`, `env.d.ts` and the route `$types` — losing more than it
// fixed. This file is inside `src/**` already, so it is in the program by the
// rule that is already there.
//
// It declares nothing itself. The side-effect import is the whole point: the
// package's own `declare module 'vitest'` block does the work, so the matchers
// this project can use stay exactly the ones it actually installed.
import '@testing-library/jest-dom/vitest';
