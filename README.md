# calendar

The days off of each country, shared by every app that moves a date to a working day (finance does for the installments of a
bank that works that way). The service only stores and serves: what a working day is, is `gocommon/businessday`.

- **Data** (`db-migration` V68): `calendar_countries` (ISO code, name, weekly days off as a weekday mask: Sunday is bit 0,
  Saturday bit 6, so Saturday + Sunday is 65) and `calendar_days` (one row per country and date: `holiday` = a day off that is
  not a weekly one, `workday` = a weekly day off that is worked to make up for a bridge day).
- **API** (`protos/calendar/v1`): `ListCountries`, `PutCountry`, `ListDays`, `PutDay`, `DeleteDay`, `ImportDays` (all or
  nothing), `CopyYear` (a starting point for next year; dates that exist are kept), `ListNonWorkingDays`, `NextBusinessDay`,
  `GetCoverage` (which years have entries). Dates are `YYYY-MM-DD`. A range with a year that has no entry is answered from the
  weekly days off alone and says `complete = false`.
- **Permissions**: `calendar:day:read` (every member: the apps ask on behalf of the user), `calendar:day:write`,
  `calendar:country:write`. The admin app page `/calendar` edits it.
- **Clients**: `gocommon/calendarclient` (cache, `Fake` for tests) returns a `businessday.Calendar`.

Local: `make up` starts it on gRPC 9095 (`WITH_CALENDAR=0` skips it); configuration in `.env.example`. Tests:
`CALENDAR_TEST_POSTGRES_URL=... go test ./...` (needs the schema of V68).

## Adding a country

1. Admin app → Holidays → **Add a country**: pick it (every ISO 3166-1 code of `gocommon/country` is offered, the ones
   that have a calendar are left out) and its weekly days off (Saturday + Sunday to start with). This is `PutCountry`
   (`calendar:country:write`); no code change or release is needed.
2. Enter the holidays of this year and the next (Import, a period, or Copy from the year before). The coverage badges stop
   warning when a year has entries; until then ranges are answered from the weekly days off alone with `complete = false`.
3. The workspaces of that country choose it in Money → Settings → Country: that list is read from
   `GET /api/calendar/countries`, so a country shows up there as soon as it has a calendar (the fixed list of the app is
   only the fallback when the call fails).

## Data it owns, and what it never reads

The service owns `calendar_countries` and `calendar_days`. `calendar_days.created_by` is a plain uuid (no foreign key to the users of identity). When identity reports an account as deleted (`ListDeletedUsers`, every 10 minutes, as the service itself with the role `identity_user_purger`), the days that user wrote keep their row (a holiday is shared data) and lose the author (`created_by = NULL`); the service then marks the user purged (`MarkUserPurged`). It runs when `CALENDAR_IDENTITY_ADDR` is set; `calendar` must be in identity's `IDENTITY_PURGE_SERVICES`.

## Setup (one time)

Commands use the [GitHub CLI](https://cli.github.com) (`gh auth login` first, with admin rights on the repositories). Package visibility and access are set in the GitHub UI (package settings). The repository, token, workflow permissions and rulesets are the same as for every service: the full commands and the JSON are in [dictionary](../dictionary/README.md#setup-one-time) (steps 1 to 7), with `calendar` instead of `dictionary`.

1. **Create the repository** `huponx/calendar` and push this folder (`gh repo create huponx/calendar --private --source . --push`). Until `protogen` has a tag with `calendar/v1`, `go.mod` cannot resolve the stubs: use the Go workspace of the monorepo (`go.work`), and pin the tag as soon as it exists (`go get github.com/huponx/protogen/go@<tag> && make tidy`).

2. **Publish `huponx/actions`**, **the token for `mm-deploy`** (`BOT_TOKEN`, or `DEPLOY_APP_ID` and `DEPLOY_APP_PRIVATE_KEY`) and the **workflow permissions** (`default_workflow_permissions=write`): dictionary steps 2, 3 and 5.

3. **GHCR packages**: after the first `main` run the packages `calendar` and `charts/calendar` exist. Link each to the repository (package settings, "Manage Actions access", role Write) and give the ArgoCD clusters pull access.

4. **Branch rulesets** for `main` (PR required, squash only, no force push or deletion) and for `release*` (merge or squash): the JSON and the `gh api` commands are in dictionary step 7. Merge the workflows to `main` first, while `main` is unprotected: status checks only show up in the ruleset picker after they have run once. The required checks are `pr / contract`, `pr / lint-test` and `pr / build / build (calendar)`; confirm the names with `gh pr checks <pr>` after the first PR run. Rulesets on a private repository need a paid GitHub plan.

5. **Database**: run the migrations of `db-migration` up to `V68` (the tables of the countries and the days) before the first deployment. The database user is the one of identity (`postgres-data-rw-credentials`).

6. **Identity: the client, the policies and the permissions.**
   - The OAuth client `calendar` (confidential, resource `calendar`, role `service_registrar`, grant `client_credentials`) and the exchange policies `gatekeeper -> calendar` (max depth 1), `finance -> calendar` (max depth 2: finance asks on behalf of the user) and `calendar -> identity` (max depth 1) are in the `SETUP_CONFIG` of `mm-deploy` `applications/<env>/identity.yaml`. The setup Job only adds policies: switch `setup.enabled` on for one sync, then off again.
   - Its secret is the Secret `calendar-client` (key `secret`), created by `make identity-secrets` in `mm-ansible` (`k8s_secrets`) and mounted as `CALENDAR_CLIENT_SECRET`.
   - At start calendar registers its permissions (`calendar:day:read`, `calendar:day:write`, `calendar:country:write`) with identity; give `calendar:day:read` to the `member` role (the apps ask on behalf of every user) and the other two to the administrators (Roles in the admin app).

7. **TLS**: the certificate of the gRPC port is `mm-deploy/infra-services/<env>/certificates/calendar.yaml` (cert-manager writes the Secret `calendar-grpc-tls`; apply it before the first sync). Its clients (finance) reach it with `FINANCE_CALENDAR_ADDR`.

8. **`mm-deploy`**: `applications/<env>/calendar.yaml` exists with the placeholder `targetRevision: "0.0.0"`: set it to the version published by the first run of the `main` flow (later versions come from the deployment PRs); check `CALENDAR_ISSUER` and the database settings. Required checks on `mm-deploy` `main`: `ci`, `diff`, `cve`, `pr-title`.

9. **gatekeeper and the admin app**: the routes `/api/calendar/...` and the upstream `calendar` are part of the gatekeeper release (`gatekeeper/routes.yaml`, rebuild `descriptors.binpb` with `make descriptors`). Release order: `db-migration`, `calendar`, `gatekeeper`, then `finance` (it reads the days off) and the `admin` and `money` web apps. A country has no days off until an administrator adds it (see below).

10. **Environments**: `dev` and `staging` are `enabled: false` in `.github/config/ci.yaml`; remove that line once their ArgoCD and `applications/<env>` exist. For production add `reviewers` and keep `automerge` off.

11. **Verify**:

    ```bash
    gh secret list -R huponx/calendar && gh variable list -R huponx/calendar
    gh run list -R huponx/calendar --workflow main.yml --limit 1          # after a merge into main
    gh pr list -R huponx/mm-deploy --label automerge                       # the deployment PR
    kubectl -n application get pods -l app.kubernetes.io/name=calendar    # running, and the permissions registered (see its log)
    ```
