# Pull every generated query out of internal/db/dbq/*.sql.go, each wrapped as
# one PREPARE statement, for the `migrate` job to type-check against a real
# schema.
#
# sqlc emits each query as `const <name> = ` followed by a Go RAW string
# literal. SQL containing a backtick could not survive that encoding, so the
# closing backtick is unambiguous and no Go parser is needed here — which
# matters, because the migrate job deliberately owns no Go and no application
# code (see the job's own comments).
#
# PREPARE and not EXECUTE: Postgres parses, resolves every identifier, and
# infers every parameter type, all without touching a row. No fixtures, no
# seed data, no ordering between queries.

/^const [A-Za-z0-9_]+ = `/ {
    # The name FIRST. sub() rewrites $0 and awk then re-splits the fields, so
    # reading $2 afterwards yields a word from the SQL rather than the const.
    name = $2
    sub(/^[^`]*`/, "")           # drop `const name = ` and the opening quote
    printf "PREPARE p_%s AS ", name
    inq = 1
}

inq {
    if (/`$/) { sub(/`$/, ""); print $0 ";"; inq = 0 }
    else print
    next
}
