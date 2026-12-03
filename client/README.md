The Android app this server offers. CI puts `librarian.apk` and its
version sidecar `librarian.apk.version` here before building the image, and the
Dockerfile copies this directory to `/app/client`. A checkout holds only this
file, so a local build offers no app: `/api/client/version` answers
`no_client_apk`.
