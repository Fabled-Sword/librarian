# Fonts vendored into this app

Every family here is licensed under the **SIL Open Font License 1.1**, which
permits bundling and redistribution inside an application. Verified against
Google Fonts' own metadata API (`fonts.google.com/metadata/fonts/<family>`),
which reports `"license": "ofl"` and `"isOpenSource": true` for each — the
first three on 2026-09-04, the reader's three on 2026-10-01.

| Family         | Designers                                        | Licence     | Upstream               |
| -------------- | ------------------------------------------------ | ----------- | ---------------------- |
| Fraunces       | Undercase Type, Phaedra Charles, Flavia Zimbardi | SIL OFL 1.1 | fraunces.undercase.xyz |
| Inter          | Rasmus Andersson                                 | SIL OFL 1.1 | rsms.me/inter          |
| JetBrains Mono | JetBrains, Philipp Nurullin, Konstantin Bulenkov | SIL OFL 1.1 | jetbrains.com/lp/mono  |

The ebook reader carries three more, declared in `../reader-fonts.css` and used
only inside a book's pages:

| Family                     | Designers                                                                                   | Licence     | Upstream                                          |
| -------------------------- | ------------------------------------------------------------------------------------------- | ----------- | ------------------------------------------------- |
| Atkinson Hyperlegible Next | Braille Institute, Applied Design Works, Elliott Scott, Megan Eiswerth, Letters From Sweden | SIL OFL 1.1 | github.com/googlefonts/atkinson-hyperlegible-next |
| Lexend                     | Bonnie Shaver-Troup, Thomas Jockin, Santiago Orozco, Héctor Gómez, Superunion               | SIL OFL 1.1 | github.com/googlefonts/lexend                     |
| Literata                   | TypeTogether                                                                                | SIL OFL 1.1 | github.com/googlefonts/literata                   |

Lexend's licence reserves the font name "RevReading Lexend"; the files here are
unmodified, so that reservation asks nothing of this app.

Atkinson Hyperlegible Next and Literata keep their italics, which the app's own
faces do not: a book leans on its italics. Lexend publishes none.

## What is here

Variable `.woff2` files, one per unicode subset, fetched from Google's font CDN
with a modern browser User-Agent (an older UA is served `.ttf` instead). One
file per subset covers the whole 400–700 weight range, so the two weights the
design system uses cost one download rather than two.

Every subset each family publishes is kept. `unicode-range` in `../fonts.css`
means no browser downloads a subset it has no use for, so keeping cyrillic,
greek and vietnamese costs a latin-only reader nothing — while dropping them
would degrade those scripts to the fallback stack silently, and only for the
people who write in them.

Fraunces has three subsets rather than seven because that is the extent of the
font's own coverage, not a choice made here.

## The licences themselves

Each family's verbatim `OFL.txt` sits beside its binaries — `OFL-fraunces.txt`,
`OFL-inter.txt`, `OFL-jetbrains-mono.txt`, `OFL-atkinson-hyperlegible-next.txt`,
`OFL-lexend.txt`, `OFL-literata.txt` — fetched once from each font's upstream
(the reader's three from the `google/fonts` repository) and committed. The OFL requires the copyright notice and licence text
to travel with the fonts, and these are that.

Fetched, not written from memory, and the reason is right there in the first
line: Fraunces is **2018**, not 2020 as the other two are. A hand-written
copyright line would have been wrong in exactly the way nobody notices.

    Copyright 2018 The Fraunces Project Authors
    Copyright 2020 The Inter Project Authors
    Copyright 2020 The JetBrains Mono Project Authors
    Copyright 2020-2024 The Atkinson Hyperlegible Next Project Authors
    Copyright 2018 The Lexend Project Authors
    Copyright 2017 The Literata Project Authors

Nothing fetches these again. They are committed files, and neither CI nor the
container build reaches out for them or for the fonts.
