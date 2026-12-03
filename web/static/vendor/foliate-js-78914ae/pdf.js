// Librarian's stand-in for foliate-js's experimental PDF adapter, which would
// pull in a 13 MB copy of PDF.js. PDFs open in Librarian's own PDF reader,
// so view.js never reaches this; if it does, it says why.
export const makePDF = async () => {
    throw new Error('PDFs open in the PDF reader, not this one.')
}
