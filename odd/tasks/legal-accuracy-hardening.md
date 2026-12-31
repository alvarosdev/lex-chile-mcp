# Legal accuracy and hardening

Apply every improvement of the v0.0.13 audit. Branch `feature/legal-accuracy-hardening` (from `develop`).
Push, PR and merge are the user's decision. Test command: `go test ./... -count=1 -race`.

## Specs

- S1. CGR getters return only the document whose identifier was requested. Live evidence: `371/2026` returns `668/2026` first and `371/2026` second. Not present: not found. Several matches: ambiguous, listing candidates. `371N26` is queried as `371/2026`.
- S2. CGR text keeps its content: `<td>100</td><td>200</td>` must not become `100200`; `multa &lt; 5 UTM y plazo &gt; 10 dias` must not become `multa 10 dias`.
- S3. `source=todos` and `source=web` describe each hit by its own type: own link, own getter, `source` field. Every search result id works with its getter. Instructivo links use `/buscadorpdf/instructivos/`.
- S4. `get_law_summary` returns derogated flag, validity window and publication date (needed by `check_law_validity`).
- S5. A BCN HTTP 500 is "not found" only with the "no se encuentra en nuestra Base de Datos" body; it is then neither retried nor counted by the breaker. Any other 500 is an upstream failure.
- S6. A `version_date` before publication is reported, not shown as an empty norm.
- S7. `find_in_norm` ignores accents and line breaks: `articulo 19` finds `Artículo 19`.
- S8. CGR fields that upstream sends are filled (universo, muestra, servicio, sector, fechas, dl_asociada, contable url/pdf_url). Dropped hits are counted and reported. `page_size` above 50 becomes 50.
- S9. Upstream protection: shared CGR rate limiter, CGR cache expiry, summary revalidation, singleflight independent of the first caller, breaker counts timeouts, response size limits enforced while reading.
- S10. Long CGR documents are paginated with `part` in every getter; search results do not carry whole documents.
- S11. HTTP: shutdown drains, slow tool calls are not cut, compose healthcheck works, ports published on loopback, warning without token, cross-origin protection, invalid `MCP_PATH`/`MCP_TRANSPORT` fail with a clear error.
- S12. `publish.yml`: tests before publishing, least privilege, no expression interpolation in shell, actions pinned by SHA.

## Tasks

- [x] T1 (S1, S3, S8) CGR identity, typed hits, links, fields; single fetch path - inline
- [x] T2 (S2) CGR sanitizer - inline
- [x] T3 (S4, S5, S6, S7, S8) BCN correctness - inline
- [x] T4 (S9) Upstream protection - inline, own commit (concurrency)
- [x] T5 (S10) CGR pagination - inline
- [x] T6 (S11) HTTP server and compose - inline, own commit (security)
- [x] T7 (S12) Release workflow - inline, own commit (delivery)

## Log

- L1. "Necesito que investigues que mejoras puedes aplicar en este repo." / "Podemos aplicar todas esas mejoras?"
- L2. Live checks (2026-12-30): real CGR `_id` is a hash for auditoria and contable and `36` for `CIC21/2026`; `371N26` returns 0 hits; web `_id` is the page URL; `/buscadorpdf/dictamenes/IN23N26/pdf` returns `error`; BCN answers 200 with an empty body for a date before publication.
- L3. T1/T2 live: `371N26` returns 371/2026; two different audits are numbered 371/2019 (selector `371/2019@<_id>`); search returns `LEN`, `DFN`, `UMN` legislation ids that the getter rejected.
- L4. T4 review (review-9bc54cb80a07cb1d) found that the first T4 commit did not wire the clients (the edit script had not run). Fixed: package commit 405316f approved, wiring in its own commit, with the review advisories (halfway answers, own time limit, panics) solved.
- L5. Review of a7aa52d (review-d6b9fee8ca46958a) approved. Its advisory on attempt timeouts was a real bug (resty drops its timeout when the context has a deadline): fixed with tests. Kept as is: a summary not confirmed in 10 minutes fails when BCN is down (stale validity must not be cited), and abandoned work keeps its turn, bounded by 50 s.
- L7. Review of T5-T7 (review-e291311f1a5e10ca) approved after one correction (contable with parte and no texto). Advisories solved in the next commit; one was a production bug: ReadTimeout canceled every call longer than 10 s.
- L6. T6: no container runtime on this machine; the static binary was checked instead (healthcheck 0/1, live tool calls, clean stop). The image itself is not built nor run.
