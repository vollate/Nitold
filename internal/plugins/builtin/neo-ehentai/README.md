# NeoEHentai

## Upgrade an existing installation

Startup automatically refreshes managed builds of the same package version in place, including recognized older releases previously synced by an admin. Configs, login links and custom grants are retained. Manual **Resync** is only needed to replace a local override or unrecognized build. Back up local edits before doing that. The gdata request now uses `POST https://e-hentai.org/api.php` without cookies; a custom HTTP grant that allowed only the old `api.e-hentai.org` host needs to be reviewed. Resync does not broaden custom grants.

## Lookup and privacy

- A manual gallery reference takes priority over archive sources. With neither available the ANeo-EHentai 2.8 order is optional cover hash, optional first `[gID]` in the cleaned title, then title. Cover search is off by default; an explicit `searchByCoverFirst: false` keeps the Nitold cover-last option.
- `stripBrackets` removes the same translation badges, DL版 and decorative symbols as the Perl plugin. The title query appends ASCII `artist:` and `language:` terms without quotes. A language-filtered miss retries once, removing only the language filter.
- Like LANraragi, the default takes the first valid gallery result, even if the displayed title differs. Review previews before applying, or enable `strictMatch` for additional matching checks, especially for automatic batches.
- Like LANraragi's `thumbhash`, the SHA-1 digest is calculated over the selected cover file **before** resizing or re-encoding. The broker returns only the digest. Update the app and runner together and check the `coverSha1` grant if using custom permissions. Thumbnail rendering (`coverThumb`) is needed only for `allowCoverUpload`, which is off by default and never uploads the original. Missing cover access does not stop title search.
- For ordinary searches leave `includeExpunged` off. It sets `f_sh=on` on both title attempts, corresponding to ANeo-EHentai's “Search only expunged galleries” option.
- A linked login is used for searches on the selected site (E-Hentai or ExHentai); both configurations must authorize GET on that host. Unlinked E-Hentai searches stay anonymous. Cookies stay in the broker and are not sent to the public upload endpoint or gdata.
- A normal miss produces an empty patch and a `no_match` event. It is counted as unchanged, just like a match whose metadata is already up to date. Neither creates a new preview to apply. Transport, access (including rejected ExHentai cookies in an HTTP 200 response), rate-limit, or response errors instead fail the run. The resulting run has a safe error code, and its logs include a more specific reason, without query text, IDs/tokens, URLs, hashes, or upstream responses.
- Follow a batch from its submission dialog or reopen it under **Settings → Jobs → View runs**. Logs become available once each run finishes and are removed according to `NITOLD_LOG_RETENTION` (30 days by default). A manager needs current archive management access and must be the run requester to see its logs. Resync cannot recover previously pruned logs.
