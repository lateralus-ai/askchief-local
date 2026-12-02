# Failure matrix

Every way the bridge talks to the outside, each way it can fail, where that
is seen, what should happen, and the test that holds it. The relay's answers
are its own (askchief-agents `relay/app.py`, `relay/tunnels.py`).

The rules every row follows:

- Errors read as what happened and what to do (`internal/tui/errors.go`); the
  driver's or relay's own words go on the details line.
- Nothing degrades silently. A relay answer that isn't what was asked for is
  shown as an error; the built-in example catalog is used only when Ask Chief
  can't be reached at all, and the screen says so and why.
- A revoked bridge says so plainly, wherever it is found out (Home, a
  catalog fetch, the tunnel), and offers to remove it (`r`) and set it up
  again with a new code.
- What the relay sends is forward compatible: fields a bridge doesn't know
  (added after it was built) are ignored, never refused.

Columns: **App** is the terminal setup app's screen; **Log** the service's
log (the Windows service's log file, or stderr / journald on Linux);
**Status** the status file beside the configuration (`status.json`, and the
public `status.json` an ordinary window's Home reads), which `askchief-bridge
status` and Home show. Status: **covered** (a test existed), **added** (a
test added with this matrix, behaviour already right), **fixed** (a test
added and the behaviour fixed with it), **GAP** (a skipped test: the right
behaviour needs a decision; see the end).

## Setup code: `POST /bridges/enroll`

Called by the setup app's first screen (and `configure -code`, unattended),
and by the service on its first connection when only an enrollment token is
saved.

| Failure | App | Log | Status | Expected | Test | Status |
|---|---|---|---|---|---|---|
| Success | Home with the bridge's and organization's names | "enrolled with the relay" | — | Token saved, enrollment token forgotten | `relay.TestEnrollConnectServe`, `TestEnrollStandalone`, `TestEnrollFailures/success` | covered |
| Body with newer fields | as success | as success | — | Ignored | `relay.TestEnrollFailures/newer_fields` | added |
| Body without a token, or malformed | "enrolling: the relay's answer had no bridge token" | same | not connected | Nothing saved | `relay.TestEnrollFailures/no_token_in_the_answer`, `/malformed` | added |
| 400 (empty code) | the screen refuses an empty code before asking | — | — | — | `relay.TestEnrollFailures/400_empty_code` | added |
| 401: code mistyped, used, expired, revoked or cancelled | "Ask Chief didn't accept this setup code: it may be mistyped, already used, expired or cancelled. Make a new one…" | rejected, waits the longest backoff | rejected | Stays on the code; nothing saved | `relay.TestRejectedEnrollment`, `TestEnrollFailures/401…`, `tui.TestSetupCodeFailuresReadPlainly` | fixed (was the relay's words) |
| 403, 404, 410 | as 401 | as 401 | as 401 | as 401 | `relay.TestEnrollFailures/403`, `/404`, `/410` | added |
| 409 | "Ask Chief couldn't take the setup code just now (409): try again in a minute" | same | not connected | Retry | `relay.TestEnrollFailures/409` | added |
| 5xx | as 409, with the status | same | not connected | Retry | `relay.TestEnrollFailures/500`, `/503`, `tui.TestSetupCodeFailuresReadPlainly` | fixed (was "enrolling: relay answered 503") |
| Network, DNS, TLS, proxy | "Can't reach Ask Chief from this server: check its internet access (HTTPS to relay.askchief.ai), and its proxy…" | "enrolling: can't reach Ask Chief: …" | not connected | Retry | `relay.TestEnrollFailures/unreachable`, `TestThroughAnHTTPSProxy`, `tui.TestSetupCodeFailuresReadPlainly` | fixed (was the dialer's words) |
| Timeout | as network | as network | not connected | Retry | `relay.TestEnrollFailures/timeout` | added |
| Code given on the command line | checked at once, same answers | — | — | — | `tui.TestACodeOnTheCommandLineIsCheckedAtOnce` | covered |

## Catalog: `GET /bridges/catalog?type=mssql`

Fetched by the setup (listing databases, reading one, applying) and, new, by
Home when it opens (`Backend.CheckLink`), so a revoked bridge is said even
when its service isn't running. The session keeps only a catalog the relay
sent: the built-in fallback and errors are asked again next time.

| Failure | App | Log | Status | Expected | Test | Status |
|---|---|---|---|---|---|---|
| Success | "This looks like Benefit ERP (7 of 7…)" | — | — | Detect, pre-tick | `catalog.TestCatalogFetchFailures/success`, `tui.TestTheFirstRun` | covered |
| Catalog with newer fields (any level) | as success | — | — | Fields it doesn't know are ignored; detection works | `catalog.TestACatalogFromANewerAskChiefStillDetects`, `TestCatalogFetchFailures/newer_catalog_fields` | fixed (whole catalog was refused: v0.6.0 broke detection for every older bridge) |
| Envelope with newer fields | as success | — | — | Ignored | `catalog.TestCatalogFetchFailures/newer_envelope_fields` | added |
| A mistyped field at signing | — | — | — | `catalog-sign` refuses it (strict), bridges don't | `catalog.TestParseChecks` | fixed |
| 401 / 403: revoked, or set up again elsewhere | goes to Home: "Ask Chief has revoked this bridge … Remove it from this server (r), then set it up again with a new code…"; Registered "✗ revoked in Ask Chief" | — | — | Never the built-in example; never "This isn't a system Ask Chief knows" | `catalog.TestCatalogFetchFailures/401…`, `/403…`, `tui.TestARevokedBridgeFoundWhileAddingADatabaseIsSaidAtOnce`, `TestARevokedBridgeFoundWhileLookingForSystems`, `TestRevokedReadsPlainlyWherever`, `TestLiveCheckLinkAsksTheRelay` | fixed (the v0.6.0 report: fell back silently) |
| 401 / 403 when Home opens | Home says revoked at once | — | — | As above | `tui.TestARevokedBridgeIsSaidWhenHomeOpens` | fixed |
| 404 (no catalog for the type) | "Ask Chief has no list of known systems for mssql bridges (404)" | — | — | Error, not the example | `catalog.TestCatalogFetchFailures/404…`, `tui.TestACatalogTheRelayRefusesIsSaid` | fixed |
| 409, 410, 5xx (503: no signing key) | "Ask Chief couldn't send its list of known systems just now (…): try again in a minute" | — | — | Error, not the example; asked again next time | `catalog.TestCatalogFetchFailures/409`, `/410`, `/500`, `/503…`, `configure.TestTheSessionAsksAgainAfterFallingBack` | fixed |
| Malformed body | "…couldn't be read: …" | — | — | Error | `catalog.TestCatalogFetchFailures/malformed_body` | fixed |
| Badly signed, unknown key, unsigned | "…was refused: the catalog's signature does not verify…" | — | — | Error; never trusted | `catalog.TestCatalogFetchFailures/badly_signed`, `/unknown_signing_key`, `/unsigned`, `TestOpenRefuses` | fixed (was a silent fallback) |
| Catalog for another bridge type | "the relay sent a catalog for "oracle"…" | — | — | Error | `catalog.TestCatalogFetchFailures/another_bridge_type` | added |
| Network, DNS, TLS, timeout | the read goes on with the built-in example, and the screen says "Ask Chief couldn't be reached for its list of known systems (…), so only the example built into the bridge was checked" | — | — | The example, said; asked again next time | `catalog.TestCatalogFetchFailures/DNS`, `/connection_refused`, `/timeout`, `TestATLSFailureIsUnreachable`, `tui.TestTheBuiltInExampleIsNeverUsedSilently`, `configure.TestTheSessionAsksAgainAfterFallingBack` | fixed (was silent) |
| Unreachable or 5xx when Home opens | Home unchanged (its status line says the link) | — | — | Quiet | `tui.TestHomeIsQuietWhenAskChiefCantBeAsked` | added |
| No token yet | the built-in example | — | — | Only before enrolling | `catalog.TestNoTokenYetIsTheBuiltInExample` | added |
| A signed file given (`--catalog`) | as success | — | — | Verified the same way | `catalog.TestSignAndOpen` | covered |

## Tunnel: `GET /bridges/connect` (websocket)

The service (or a bridge run in a window or container) holds it; the setup
app reads what happened from the status file.

| Failure | App (Home) | Log | Status | Expected | Test | Status |
|---|---|---|---|---|---|---|
| Success | "● online …" | "connected to the relay" | connected, refreshed with each heartbeat | Handshake, heartbeats | `relay.TestEnrollConnectServe`, `TestHeartbeatCarriesExtraAndNotifyReachesTheRelay`, `tui.TestHomeSaysWhetherTheBridgeRuns` | covered |
| 401 / 403 at the handshake (an unaccepted websocket is HTTP 403) | "✗ revoked in Ask Chief", "remove it (r) and set it up again with a new code" | "…rejected this bridge's credential (403): revoked…" | rejected | Longest backoff, no hammering | `relay.TestConnectFailures/401…`, `/403…`, `TestBackoff`, `tui.TestHomeReadsEachRelayFailureFromTheStatusFile`, `TestLiveStatusReadsTheBridgesStatusFile` | covered |
| 404, 502, 503 at the handshake | "● offline: connecting: the relay answered 503 …" | same | that error | Retry with backoff | `relay.TestConnectFailures/404…`, `/502…`, `/503…` | fixed (was "bad handshake") |
| Network, DNS, TLS, proxy, timeout | "● offline: connecting: can't reach Ask Chief: …" | same | that error | Retry with backoff | `relay.TestConnectFailures/unreachable`, `TestThroughAnHTTPSProxy` | fixed (said plainly) |
| Closed 4000 (another copy of the bridge connected) | "● offline: another copy of this bridge connected … and replaced this one" | same | that error | Said plainly; see GAP 1 | `relay.TestConnectFailures/4000…`, `TestTwoCopiesOfOneBridgeDoNotFlap` | fixed (wording) / GAP 1 |
| Closed 4001 (revoked in Ask Chief, or revoked itself) | revoked, at once | "…: the bridge was revoked in Ask Chief (close 4001)" | rejected | Revoked at once (not after the next refused connect); longest backoff | `relay.TestConnectFailures/4001…`, `TestARevokedBridgeBacksOffAndTellsTheStatus`, `tui.TestHomeReadsEachRelayFailureFromTheStatusFile` | fixed (was "websocket: close 4001" and a reconnect within seconds) |
| Closed 4002 (set up again with a new code) | revoked | "…set up again with a new code, which replaced this copy's credential (close 4002)" | rejected | As 4001 | `relay.TestConnectFailures/4002…` | fixed |
| Closed 4401 (token no longer valid while connecting) | revoked | "…no longer accepts this bridge's token (close 4401)" | rejected | As 4001 | `relay.TestConnectFailures/4401…` | fixed |
| Closed 1000, 1001 (relay deploy), 1011 | "● offline: …" briefly | the close | that error | Reconnect within seconds | `relay.TestConnectFailures/1000…`, `/1001…`, `/1011…`, `TestBackoffResetsOnceConnected` | added |
| Dropped without a close frame | as above | as above | that error | Reconnect within seconds | `relay.TestConnectFailures/dropped…` | added |
| No credential at all | — | "no credential configured" | rejected | — | (config refuses a file without one: `config.TestInvalid`) | covered |

## Tunnel messages (relay to bridge, bridge to relay)

| Message | Failure | Log | Expected | Test | Status |
|---|---|---|---|---|---|
| `initialize`, `tools/*` | newer fields; unknown protocol version | — | Answered (its newest known version) | `mcp.TestTunnelMessagesFromANewerOrBrokenRelay`, `TestInitializeAndList` | added |
| Any request | unknown method | — | `-32601`; the tunnel stays | `mcp.TestTunnelMessagesFromANewerOrBrokenRelay`, `TestProtocolErrors` | covered |
| Any message | not JSON | — | `-32700`; the tunnel stays | `mcp.TestProtocolErrors` | covered |
| `bridge/identity` | newer fields / empty name / malformed | "the bridge's name in Ask Chief" | Newer fields ignored; empty or malformed dropped | `mcp.TestTheBridgesNameFromAskChief`, `TestTunnelMessagesFromANewerOrBrokenRelay`, `TestTheNameFromAskChiefIsKept` | covered |
| `bridge/rotate_token` | newer fields / empty or non-string token | "bridge token rotated" / "saving the rotated token failed" | Saved for the next connection; malformed dropped | `mcp.TestRotateToken`, `TestTunnelMessagesFromANewerOrBrokenRelay`, `relay.TestEnrollConnectServe` | covered |
| `bridge/set_writes` | newer fields | — | Read; writes stay refused | `mcp.TestWritesStayRefusedEvenWhenEnabled` | covered |
| `bridge/desired_version` | newer fields / malformed | "an unreadable desired version" | Newer fields ignored | `main.TestADesiredVersionWithNewerFieldsIsRead`, `mcp.TestCareNotificationsReachTheirHooks` | added |
| `bridge/restart` | not an installed service | "ignored: not running as an installed service" | Ignored | `main.TestOnlyTheInstalledServiceUpdatesItself` (the runtime it decides by) | covered |
| `bridge/diagnostics` | no request id / doesn't fit / disconnected | "sending the logs failed" | Not sent; logged | `main.TestTheDiagnosticsReportIsRedactedAndFits` | covered |
| unknown notification | — | — | Ignored | `mcp.TestTunnelMessagesFromANewerOrBrokenRelay` | added |
| `bridge/heartbeat` (bridge to relay) | send fails | "sending a heartbeat failed" | The connection's read ends it; reconnect | `relay.TestHeartbeatCarriesExtraAndNotifyReachesTheRelay` | covered |

## Removing the bridge: `POST /bridges/self/revoke`

From Home's remove (`r`), and `askchief-bridge uninstall`.

| Failure | App (Removed screen) | `uninstall` | Expected | Test | Status |
|---|---|---|---|---|---|
| 2xx | "✓ Ask Chief revoked it" | "Ask Chief revoked the bridge." | Settings deleted | `relay.TestSelfRevoke`, `TestSelfRevokeFailures`, `tui.TestRemoveTheBridgeFromThisServer`, `main.TestUninstallRevokesTheBridgeFirst` | covered |
| 401 (already revoked) | as 2xx | as 2xx | Done | `relay.TestSelfRevoke`, `TestSelfRevokeFailures` | covered |
| 403, 404, 409, 410, 5xx | "! Ask Chief didn't confirm revoking it (… the relay answered 503): revoke it in Ask Chief, Connectors → Organization → Bridges"; the rest goes on | "Couldn't reach Ask Chief to revoke the bridge (…): revoke it in Ask Chief…" | Removed here; told to revoke there | `relay.TestSelfRevokeFailures`, `tui.TestRemovingWhenAskChiefDoesntConfirmTheRevoke` | fixed (the app said "couldn't reach") |
| Network, DNS, TLS, timeout | "! couldn't reach Ask Chief (…): revoke it in Ask Chief…" | as above | As above | `relay.TestSelfRevokeFailures`, `tui.TestRemoveANeverInstalledBridgeOffline`, `main.TestUninstallRevokesTheBridgeFirst` | covered |
| Never enrolled | nothing asked | nothing asked | — | `main.TestUninstallRevokesTheBridgeFirst` | covered |

## Updates: the release files (`SHA256SUMS`, its signature, the binary)

Only an installed service downloads; the outcome is the update state, which
Home's Version line and the heartbeat show.

| Failure | App (Home) | Log | Expected | Test | Status |
|---|---|---|---|---|---|
| Success | the new version | "update installed; restarting into it" | Swapped, probation, kept once stable | `update.TestAVerifiedReleaseIsSwappedInAndTheBridgeRestarts`, `TestTheNewVersionIsHealthyOnceItStaysConnected` | covered |
| 401, 403, 404, 409, 410, 5xx, too large, unreachable | "updating to v… failed: GET …: 404 Not Found" | "update failed before installing" | Nothing installed, failed recorded | `update.TestDownloadFailures`, `TestReleasesThatDoNotVerifyAreRefused/no_signature` | added |
| Bad signature, another key, another version, tampered binary or sums, wrong URL | failed, why | as above | Never installed | `update.TestReleasesThatDoNotVerifyAreRefused` | covered |
| New version never connects, or keeps stopping | "… was rolled back: …" | rollback | Rolled back | `update.TestANewVersionThatNeverConnectsIsRolledBackAtItsDeadline`, `TestANewVersionThatKeepsStoppingIsRolledBack` | covered |
| Not a service (window, container), or no release key | "v… available" | — | Reported only | `update.TestDockerAndAWindowOnlyReportTheUpdate`, `TestABuildWithoutAKeyOnlyReportsTheUpdate` | covered |

## SQL Server (the setup)

| Call | Failure | App | Expected | Test | Status |
|---|---|---|---|---|---|
| Reach the server (TCP) | no answer | "no answer from DELIA-01 on port 1433…"; stays | Stay on the server step | `tui.TestTheServerMustAnswer` | covered |
| Sign in | login failed | "The login "sa" can't sign in to DELIA-01: check the name and password." | Stay on the sign-in, password focused | `tui.TestSignInWithAWrongPasswordStaysOnTheSignIn`, `TestDriverErrorsReadAsSentences`, `TestSQLServerFailuresReadPlainly` | covered |
| Sign in | server unreachable, DNS, refused, timeout | "Can't reach DELIA-01: check its name, that SQL Server is running…" | Stay | `tui.TestSignInToAServerOutOfReachStays`, `TestSQLServerFailuresReadPlainly` | covered |
| Sign in | Windows sign-in only | "… only accepts Windows sign-in …"; Windows chosen | — | `tui.TestSigninOnAWindowsOnlyServer` | covered |
| Sign in | certificate not trusted | "… certificate isn't trusted. … tick "Trust the server's certificate"" | — | `tui.TestDriverErrorsReadAsSentences`, `TestTheServersOwnCertificateCanBeTrusted` | covered |
| Sign in (Windows account) | not allowed from an ordinary window | "Continue as administrator" | Elevate, or another sign-in | `tui.TestAnOrdinaryWindowOffersToContinueAsAdministrator`, `TestAnAdministratorStillRefusedSeesWhy` | covered |
| List databases | no permission to list | the name can be typed | — | `tui.TestADatabaseCanBeTypedWhenTheyCantBeListed`, `TestAWindowsAccountThatCantListIsNoError` | covered |
| List databases | catalog says revoked | Home, revoked | — | `tui.TestARevokedBridgeFoundWhileLookingForSystems` | fixed |
| Inventory / inspect | database gone, or no access | "… can't open BDELIA: it has no access to that database…" | Stay on the sign-in | `tui.TestAFailedInspectKeepsThePasswordFocused`, `TestSQLServerFailuresReadPlainly` | covered |
| Apply grants | permission denied | "… isn't allowed to do this on BDELIA. Sign in with an administrator login…" | Nothing changed (one transaction) | `tui.TestSQLServerFailuresReadPlainly`, `db.TestGrantsRoundTripOnSQLServer` (integration) | added |
| Remove a database | the server refuses | the error, on the remove screen; nothing forgotten, no restart | — | `tui.TestRemovingADatabaseTheServerRefuses` | added |
| Remove a database / the bridge | admin sign-in fails | "… can't sign in …" "Nothing was removed." | Nothing removed | `tui.TestRemoveTheBridgeWithAWrongAdminPasswordRemovesNothing`, `TestUninstallWithAWrongAdminPasswordRemovesNothing` | covered |
| Drop the login | already gone or no permission | "✗ couldn't drop the login "askchief" on … (drop it yourself)"; the rest goes on | — | `tui.TestRemovingTheBridgeWhenALoginCantBeDropped` | added |

## Local state

| State | App | Service | Expected | Test | Status |
|---|---|---|---|---|---|
| Configuration missing | the setup code screen (fresh) | won't start: "no such file" | — | `main.TestAFreshInstallStartsAnUnsavedConfiguration`, `TestConfigurationStates` | covered |
| Configuration unreadable (the service's, from an ordinary window) | Home from the public status; each change asks for an administrator | — | — | `tui.TestALockedHomeSaysWhatItCan`, `TestHomeReadsThePublicStatus` | covered |
| Configuration unreadable (other) | ends with the error | won't start | Never taken as fresh | `main.TestConfigurationStates` | added |
| Configuration corrupt | ends with the JSON decoder's words, the file named | won't start (crash-loop backoff) | Plain sentence and a way on | `main.TestConfigurationStates`, `TestACorruptConfigurationSaysWhatToDo` | GAP 3 |
| Configuration with fields from a newer bridge (after a rollback) | refused | won't start | Read | `main.TestAConfigurationFromANewerBridgeIsRead` | GAP 2 |
| Settings saved by the setup while the service runs, then a rename or token rotation from Ask Chief | — | saves its own copy over them | Neither loses the other's change | `main.TestTheServiceNeverOverwritesTheSetupsChanges` | GAP 4 |
| Status file missing | "not yet: …" | — | — | `tui.TestLiveStatusReadsTheBridgesStatusFile`, `status.TestWriteReadHealthy` | covered |
| Status file corrupt | not online, not revoked | — | — | `tui.TestHomeReadsEachRelayFailureFromTheStatusFile` | added |
| Status stale (no heartbeat for 90 s) | "● offline: last connected … ago: is the bridge running?" | — | — | `tui.TestHomeSaysWhetherTheBridgeRuns`, `status.TestWriteReadHealthy` | covered |
| Service not installed | "not yet: install it as a service (i)" | — | — | `tui.TestHomeSaysWhetherTheBridgeRuns`, `TestHomeFinishesAnInterruptedInstall` | covered |
| Service installed, run again by hand | — | refused | Only the service runs | `main.TestARunBesideTheRunningServiceIsRefused`, `TestTheServicesSettingsRestartItAndNeverRunHere` | covered |
| Elevated or not | changes ask for an administrator; a declined prompt changes nothing | the service's copy never runs elevated | — | `tui.TestADeclinedPromptChangesNothing`, `TestTheseChangesAskForAnAdministrator`, `main.TestTheServiceCopyNeverRunsAsAnAdministrator` | covered |
| Revoked, and a new code wanted | Home offers remove (r), then a fresh setup | — | See GAP 5 | `tui.TestARevokedBridgeTakesANewCodeKeepingItsDatabases` | GAP 5 |
| Crash loop | Home: the crash loop in the heartbeat | waits longer before each start | — | `update.TestThreeUncleanEndsInTenMinutesAreACrashLoop` | covered |

## Open gaps (decisions)

1. **Two copies of one bridge flap** (close 4000). A copied configuration, or
   a container beside the service, connect with one token; each replaces the
   other within seconds, forever. Recommended: after a 4000, wait the longest
   backoff and write "another copy of this bridge is connected" to the status
   file (Home shows it); Ask Chief shows both machines. Which copy should win
   is the decision.
2. **A configuration from a newer bridge stops an older one.**
   `config.Load` refuses unknown fields, so an updater rollback after a newer
   version saved a new field leaves the bridge unable to start. Recommended:
   read leniently and keep unknown fields on save (a raw map beside the
   struct). The decision: losing typo detection in hand-edited
   configurations.
3. **A corrupt configuration ends with the decoder's words.** Recommended:
   "The bridge's settings at … can't be read (…). Restore them from a backup,
   or remove the bridge and set it up again with a new code." Whether the app
   should offer to start over (and what happens to the SQL logins the old
   settings named) is the decision.
4. **The service overwrites the setup's saved changes.** `fileCredentials`
   saves the service's in-memory settings when Ask Chief renames the bridge or
   rotates its token; a database the setup saved meanwhile, before the
   service restarts, is lost. Recommended: re-read the file and change only
   the field (under a lock file shared with the setup).
5. **A revoked bridge can only be removed, then set up from scratch.**
   Recommended: on a revoked Home, "Enter a new setup code" that enrolls as a
   new bridge and keeps the databases, logins and choices (the service
   restarted). The decision: whether a new bridge in Ask Chief should inherit
   what the old one was allowed to read without a fresh review.
