# Failure matrix

Every way the bridge talks to the outside, each way it can fail, where that
is seen, what should happen, and the test that holds it. The relay's answers
are its own (askchief-agents `relay/app.py`, `relay/tunnels.py`).

The rules every row follows:

- Errors read as what happened and what to do (`internal/tui/errors.go`); the
  driver's or relay's own words go on the details line.
- Nothing degrades silently. A relay answer that isn't what was asked for, or
  no answer at all, is shown as an error; the binary carries no catalog to
  fall back on.
- A revoked bridge says so plainly, wherever it is found out (Home, a
  catalog fetch, the tunnel), and offers a new setup code (`n`, keeping its
  databases, logins and choices) or removing it (`r`).
- What the relay sends is forward compatible: fields a bridge doesn't know
  (added after it was built) are ignored, never refused.

Columns: **App** is the terminal setup app's screen; **Log** the service's
log (the Windows service's log file, or stderr / journald on Linux);
**Status** the status file beside the configuration (`status.json`, and the
public `status.json` that `askchief-bridge status` reads without an
administrator), which `askchief-bridge status` and Home show. Status: **covered** (a test existed), **added** (a
test added with this matrix, behaviour already right), **fixed** (a test
added and the behaviour fixed with it). The gaps this matrix first found
were decided and fixed (see the end).

## Setup code: `POST /bridges/enroll`

Called by the setup app's first screen (and `configure -code`, unattended):
the only way a bridge gets its token. The service never enrolls: with no
token it asks the relay nothing (`relay.TestNoTokenNeverReachesTheRelay`).

| Failure | App | Log | Status | Expected | Test | Status |
|---|---|---|---|---|---|---|
| Success | Home with the bridge's and organization's names | — | — | Token saved | `relay.TestEnrollStandalone`, `TestEnrollFailures/success` | covered |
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
sent: errors are asked again next time.

| Failure | App | Log | Status | Expected | Test | Status |
|---|---|---|---|---|---|---|
| Success | "This looks like Benefit ERP (7 of 7…)" | — | — | Detect, pre-tick | `catalog.TestCatalogFetchFailures/success`, `tui.TestTheFirstRun` | covered |
| Catalog with newer fields (any level) | as success | — | — | Fields it doesn't know are ignored; detection works | `catalog.TestACatalogFromANewerAskChiefStillDetects`, `TestCatalogFetchFailures/newer_catalog_fields` | fixed (whole catalog was refused: v0.6.0 broke detection for every older bridge) |
| Envelope with newer fields | as success | — | — | Ignored | `catalog.TestCatalogFetchFailures/newer_envelope_fields` | added |
| A mistyped field at signing | — | — | — | `catalog-sign` refuses it (strict), bridges don't | `catalog.TestParseChecks` | fixed |
| 401 / 403: revoked, or set up again elsewhere | goes to Home: "Ask Chief has revoked this bridge … Enter a new setup code from Ask Chief's Connectors page (n) to connect it again with the same databases, or remove it from this server (r)."; Registered "✗ revoked in Ask Chief" | — | — | Never the built-in example; never "This isn't a system Ask Chief knows" | `catalog.TestCatalogFetchFailures/401…`, `/403…`, `tui.TestARevokedBridgeFoundWhileAddingADatabaseIsSaidAtOnce`, `TestARevokedBridgeFoundWhileLookingForSystems`, `TestRevokedReadsPlainlyWherever`, `TestLiveCheckLinkAsksTheRelay` | fixed (the v0.6.0 report: fell back silently) |
| 401 / 403 when Home opens | Home says revoked at once | — | — | As above | `tui.TestARevokedBridgeIsSaidWhenHomeOpens` | fixed |
| 404 (no catalog for the type) | "Ask Chief has no list of known systems for mssql bridges (404)" | — | — | Error, not the example | `catalog.TestCatalogFetchFailures/404…`, `tui.TestACatalogTheRelayRefusesIsSaid` | fixed |
| 409, 410, 5xx (503: no signing key) | "Ask Chief couldn't send its list of known systems just now (…): try again in a minute" | — | — | Error, not the example; asked again next time | `catalog.TestCatalogFetchFailures/409`, `/410`, `/500`, `/503…`, `configure.TestTheSessionAsksAgainAfterFallingBack` | fixed |
| Malformed body | "…couldn't be read: …" | — | — | Error | `catalog.TestCatalogFetchFailures/malformed_body` | fixed |
| Badly signed, unknown key, unsigned | "…was refused: the catalog's signature does not verify…" | — | — | Error; never trusted | `catalog.TestCatalogFetchFailures/badly_signed`, `/unknown_signing_key`, `/unsigned`, `TestOpenRefuses` | fixed (was a silent fallback) |
| Catalog for another bridge type | "the relay sent a catalog for "oracle"…" | — | — | Error | `catalog.TestCatalogFetchFailures/another_bridge_type` | added |
| Network, DNS, TLS, timeout | stays on the sign-in: "Can't reach Ask Chief from this server for its list of known systems: check its internet access (HTTPS to relay.askchief.ai), and its proxy (HTTPS_PROXY) if it uses one, then try again (Enter)."; the dialer's words on the details line | — | — | An error, never the built-in example; Enter tries again | `catalog.TestCatalogFetchFailures/DNS`, `/connection_refused`, `/timeout`, `TestATLSFailureIsUnreachable`, `tui.TestAskChiefOutOfReachIsSaidAndTriedAgain`, `configure.TestTheSessionAsksAgainAfterAskChiefWasOutOfReach` | fixed (was the example, said; before that silent) |
| Unreachable or 5xx when Home opens | Home unchanged (its status line says the link) | — | — | Quiet | `tui.TestHomeIsQuietWhenAskChiefCantBeAsked` | added |
| No token yet | "the bridge isn't enrolled yet: enroll it with its setup code … first" | — | — | No catalog: the binary has none (the example is a test fixture); the relay isn't asked | `catalog.TestNoTokenYetIsNoCatalog` | fixed (was the built-in example) |
| A signed file given (`--catalog`) | as success | — | — | Verified the same way | `catalog.TestSignAndOpen` | covered |

## Tunnel: `GET /bridges/connect` (websocket)

The service (or a bridge run in a window or container) holds it; the setup
app reads what happened from the status file.

| Failure | App (Home) | Log | Status | Expected | Test | Status |
|---|---|---|---|---|---|---|
| Success | "● online …" | "connected to the relay" | connected, refreshed with each heartbeat | Handshake, heartbeats | `relay.TestConnectServe`, `TestHeartbeatCarriesExtraAndNotifyReachesTheRelay`, `tui.TestHomeSaysWhetherTheBridgeRuns` | covered |
| 401 / 403 at the handshake (an unaccepted websocket is HTTP 403) | "✗ revoked in Ask Chief", "enter a new setup code (n), or remove it (r)" | "…rejected this bridge's credential (403): revoked…" | rejected | Longest backoff, no hammering | `relay.TestConnectFailures/401…`, `/403…`, `TestBackoff`, `tui.TestHomeReadsEachRelayFailureFromTheStatusFile`, `TestLiveStatusReadsTheBridgesStatusFile` | covered |
| 404, 502, 503 at the handshake | "● offline: connecting: the relay answered 503 …" | same | that error | Retry with backoff | `relay.TestConnectFailures/404…`, `/502…`, `/503…` | fixed (was "bad handshake") |
| Network, DNS, TLS, proxy, timeout | "● offline: connecting: can't reach Ask Chief: …" | same | that error | Retry with backoff | `relay.TestConnectFailures/unreachable`, `TestThroughAnHTTPSProxy` | fixed (said plainly) |
| Closed 4000 (another copy of the bridge connected) | "● offline: another copy of this bridge is connected to Ask Chief with the same credential and replaced this one (close 4000): this copy tries again in a few minutes; stop the copy that shouldn't run", shown for as long as it waits | same | that error (not revoked) | The newest copy wins; the replaced one waits the longest backoff before trying again, so the two never flap | `relay.TestConnectFailures/4000…`, `TestTwoCopiesOfOneBridgeDoNotFlap`, `tui.TestHomeReadsEachRelayFailureFromTheStatusFile` | fixed (was a reconnect within seconds, replacing the other in turn, forever) |
| Closed 4001 (revoked in Ask Chief, or revoked itself) | revoked, at once | "…: the bridge was revoked in Ask Chief (close 4001)" | rejected | Revoked at once (not after the next refused connect); longest backoff | `relay.TestConnectFailures/4001…`, `TestARevokedBridgeBacksOffAndTellsTheStatus`, `tui.TestHomeReadsEachRelayFailureFromTheStatusFile` | fixed (was "websocket: close 4001" and a reconnect within seconds) |
| Closed 4002 (set up again with a new code) | revoked | "…set up again with a new code, which replaced this copy's credential (close 4002)" | rejected | As 4001 | `relay.TestConnectFailures/4002…` | fixed |
| Closed 4401 (token no longer valid while connecting) | revoked | "…no longer accepts this bridge's token (close 4401)" | rejected | As 4001 | `relay.TestConnectFailures/4401…` | fixed |
| Closed 1000, 1001 (relay deploy), 1011 | "● offline: …" briefly | the close | that error | Reconnect within seconds | `relay.TestConnectFailures/1000…`, `/1001…`, `/1011…`, `TestBackoffResetsOnceConnected` | added |
| Dropped without a close frame | as above | as above | that error | Reconnect within seconds | `relay.TestConnectFailures/dropped…` | added |
| No credential at all | — | "no credential configured" | rejected | — | (config refuses a file without one: `config.TestInvalid`) | covered |

## Tunnel messages (relay to bridge, bridge to relay)

| Message | Failure | Log | Expected | Test | Status |
|---|---|---|---|---|---|
| `server/discover`, `tools/*` | newer fields | — | Answered, the newer fields ignored | `mcp.TestTunnelMessagesFromANewerOrBrokenRelay`, `TestDiscoverAndList` | added |
| any request | another MCP version than 2026-07-28, or none (`initialize` among them) | — | Refused, -32022 naming 2026-07-28; nothing runs | `mcp.TestARequestOfAnotherVersionIsRefused` | added |
| Any request | unknown method | — | `-32601`; the tunnel stays | `mcp.TestTunnelMessagesFromANewerOrBrokenRelay`, `TestProtocolErrors` | covered |
| Any message | not JSON | — | `-32700`; the tunnel stays | `mcp.TestProtocolErrors` | covered |
| `bridge/identity` | newer fields / empty name / malformed | "the bridge's name in Ask Chief" | Newer fields ignored; empty or malformed dropped | `mcp.TestTheBridgesNameFromAskChief`, `TestTunnelMessagesFromANewerOrBrokenRelay`, `TestTheNameFromAskChiefIsKept` | covered |
| `bridge/rotate_token` | newer fields / empty or non-string token | "bridge token rotated" / "saving the rotated token failed" | Saved for the next connection; malformed dropped | `mcp.TestRotateToken`, `TestTunnelMessagesFromANewerOrBrokenRelay`, `relay.TestConnectServe` | covered |
| `bridge/set_writes` | newer fields | — | Read; writes stay refused | `mcp.TestWritesStayRefusedEvenWhenEnabled` | covered |
| `bridge/desired_version` | newer fields / malformed | "an unreadable desired version" | Newer fields ignored | `main.TestADesiredVersionWithNewerFieldsIsRead`, `mcp.TestCareNotificationsReachTheirHooks` | added |
| `bridge/restart` | not an installed service | "ignored: not running as an installed service" | Ignored | `main.TestOnlyTheInstalledServiceUpdatesItself` (the runtime it decides by) | covered |
| `bridge/diagnostics` | no request id / doesn't fit / disconnected | "sending the logs failed" | Not sent; logged | `main.TestTheDiagnosticsReportIsRedactedAndFits` | covered |
| unknown notification | — | — | Ignored | `mcp.TestTunnelMessagesFromANewerOrBrokenRelay` | added |
| `bridge/heartbeat` (bridge to relay) | send fails | "sending a heartbeat failed" | The connection's read ends it; reconnect | `relay.TestHeartbeatCarriesExtraAndNotifyReachesTheRelay` | covered |

## Removing the bridge: `POST /bridges/self/revoke`

From Home's remove (`r`) and `askchief-bridge uninstall`.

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
| Reach the server (TCP) | no answer | "no answer from TAVIA-01 on port 1433…"; stays | Stay on the server step | `tui.TestTheServerMustAnswer` | covered |
| Reach the server (TCP) | a server on this machine, no port, refused | — (signing in tries shared memory) | Go on to the sign-in | `tui.TestTheReachCheckLeavesALocalServerToSharedMemory` | covered |
| Server typed with its port (`host,port`, `host:port`) or `host\MSSQLSERVER` | — | the port reaches the check, the look, the sign-in and the service | — | `sqladdr.TestParseReadsEveryWayAServerIsWritten`, `tui.TestTheServerStepTakesAPortEitherWay`, `TestALookTakesAServerWithItsPort`, `db.TestDSNTakesTheServerInEveryForm` | fixed |
| Look / sign in | a server on this machine refuses 1433 | "Can't reach localhost on port 1433. SQL Server may listen on another port: … xp_readerrorlog …" | Stay | `tui.TestDriverErrorsReadAsSentences` | fixed |
| Sign in | login failed | "The login "sa" can't sign in to TAVIA-01: check the name and password." | Stay on the sign-in, password focused | `tui.TestSignInWithAWrongPasswordStaysOnTheSignIn`, `TestDriverErrorsReadAsSentences`, `TestSQLServerFailuresReadPlainly` | covered |
| Sign in | server unreachable, DNS, refused, timeout | "Can't reach TAVIA-01: check its name, that SQL Server is running…" | Stay | `tui.TestSignInToAServerOutOfReachStays`, `TestSQLServerFailuresReadPlainly` | covered |
| Sign in | Windows sign-in only | "… only accepts Windows sign-in …"; Windows chosen | — | `tui.TestSigninOnAWindowsOnlyServer` | covered |
| Sign in | certificate not trusted | "… certificate isn't trusted. … tick "Trust the server's certificate"" | — | `tui.TestDriverErrorsReadAsSentences`, `TestTheServersOwnCertificateCanBeTrusted` | covered |
| Sign in (Windows account) | not allowed (the setup runs as an administrator already) | "Your Windows account can't open BDEMO: it has no access there, even as administrator. Ask your DBA, or choose another way to sign in." | Stay on the sign-in | `tui.TestAWindowsSignInRefusedSeesWhy`, `TestDriverErrorsReadAsSentences` | covered |
| List databases | no permission to list | the name can be typed | — | `tui.TestADatabaseCanBeTypedWhenTheyCantBeListed`, `TestAWindowsAccountThatCantListIsNoError` | covered |
| List databases | catalog says revoked | Home, revoked | — | `tui.TestARevokedBridgeFoundWhileLookingForSystems` | fixed |
| Inventory / inspect | database gone, or no access | "… can't open BTAVIA: it has no access to that database…" | Stay on the sign-in | `tui.TestAFailedInspectKeepsThePasswordFocused`, `TestSQLServerFailuresReadPlainly` | covered |
| Apply grants | permission denied | "… isn't allowed to do this on BTAVIA. Sign in with an administrator login…" | Nothing changed (one transaction) | `tui.TestSQLServerFailuresReadPlainly`, `db.TestGrantsRoundTripOnSQLServer` (integration) | added |
| Remove a database | the server refuses | the error, on the remove screen; nothing forgotten, no restart | — | `tui.TestRemovingADatabaseTheServerRefuses` | added |
| Remove a database / the bridge | admin sign-in fails | "… can't sign in …" "Nothing was removed." | Nothing removed | `tui.TestRemoveTheBridgeWithAWrongAdminPasswordRemovesNothing`, `TestUninstallWithAWrongAdminPasswordRemovesNothing` | covered |
| Remove the bridge's logins (Home's remove, `uninstall --database`: one path, `configure.Session.RemoveLogins`) | — | each database as "Remove this database": the setup's logins and the Windows sign-in's service account dropped; a shared login only with the last database using it; a DBA's left alone | — | `configure.TestRemoveLoginsDropsTheBridgesOwnOnce`, `TestRemoveLoginsKeepsALoginAnotherDatabaseUses`, `tui.TestRemoveTheBridgeDropsTheWindowsSignInsLoginToo`, `main.TestUninstallDatabaseReportsEachLogin` | fixed (`uninstall --database` dropped the setup's login even for Windows sign-in, leaving the service account's, and dropped shared logins at the first database) |
| Drop the login | already gone or no permission | "✗ couldn't drop the login "askchief" on … (drop it yourself)"; the rest go on (a login shared with it stays); `uninstall --database` stops before uninstalling | — | `tui.TestRemovingTheBridgeWhenALoginCantBeDropped`, `configure.TestRemoveLoginsKeepsALoginStillInUse`, `db.TestRevokedAlready` (a user already gone is no failure) | added |

## Local state

| State | App | Service | Expected | Test | Status |
|---|---|---|---|---|---|
| Configuration missing | the setup code screen (fresh) | won't start: "no such file" | — | `main.TestAFreshInstallStartsAnUnsavedConfiguration`, `TestConfigurationStates` | covered |
| Configuration unreadable (other) | ends with the error | won't start | Never taken as fresh | `main.TestConfigurationStates` | added |
| Configuration corrupt | ends with "The bridge's settings at <path> can't be read: restore them, or remove the bridge and set it up again." and "Details: <the decoder's words>" (the window waits for Enter when started from Explorer) | won't start, logging the same (crash-loop backoff) | Plain sentence and a way on | `main.TestConfigurationStates`, `TestACorruptConfigurationSaysWhatToDo`, `config.TestACorruptFileIsUnreadable` | fixed (was the decoder's words) |
| Configuration with fields from a newer bridge (after a rollback) | read | read | Read, and the fields kept when this version saves (at any level: a connection's, a selection's) | `main.TestAConfigurationFromANewerBridgeIsRead`, `config.TestFieldsFromANewerBridgeAreReadAndKept` | fixed (was refused: the bridge couldn't start) |
| Settings saved by the setup while the service runs, then a rename or token rotation from Ask Chief (or a password rotation), and the setup saving again | — | — | Neither loses the other's change: each save, under a lock file both take (`.config.json.lock`; flock on Linux, LockFileEx on Windows), reads the file as it is and changes only what that writer changed; a database either side removed stays removed, whatever the other changed in it; a login's password state (password, next password, last rotated) merges as one, and a rotation writes each step to every database sharing the login from the file as it is now, so a removal mid-rotation never leaves one without the login's password; after saving, each writer's copy is what the file holds (a rotated token is used at once); the lock file is its folder owner's, whoever made it | `main.TestTheServiceNeverOverwritesTheSetupsChanges`, `config.TestTwoWritersKeepEachOthersChanges`, `TestSavesAtOnceKeepEveryChange`, `TestARemovedDatabaseNeverComesBack`, `TestASavedCopyIsWhatTheFileHolds`, `TestAPasswordRotationMergesWhole`, `TestALockRootMadeGoesToTheFolderOwner`, `configure.TestRotateSoonKeepsARotationSavedMeanwhile`, `main.TestASharedLoginRotationSurvivesARemoval`, `config.TestAFailedUpdateChangesNothing`, `tui.TestLiveReadsTheConfigurationUnderItsLock` | fixed (the service saved its own copy over the setup's) |
| A database of a type or sign-in this version doesn't know (a newer bridge's, after a rollback) | Home: "✗ ORCL ora-01 · its type "oracle" needs a newer version of the bridge" | "a database this version can't read is left out; update the bridge" | Set aside and kept in the file; the other databases run; never a crash loop; a new database may not take its name or its server and database | `main.TestAConnectionFromANewerBridgeDoesNotStopTheBridge`, `config.TestAConnectionFromANewerBridgeIsSetAside`, `tui.TestHomeShowsADatabaseThatNeedsANewerBridge`, `config.TestASetAsideNameIsNotTaken` | fixed (Validate refused the whole file) |
| A password rotation's ALTER LOGIN answered with an error (a timeout, a dropped connection: the server may have changed it all the same) | — | "rotating the login's password failed" | The next password stays saved (for every database sharing the login); a minute later, and at each start, whichever password signs in is kept and the other dropped; neither (the server out of reach): tried again | `db.TestARotationWhoseAnswerIsLostKeepsTheNextPassword`, `TestRecoverSettlesWhicheverPasswordTheServerHas`, `main.TestAnUnsettledRotationIsSettledForEveryDatabaseSharingTheLogin` | fixed (the next password was dropped: a change the server made left no working password) |
| Status file missing | "not yet: …" | — | — | `tui.TestLiveStatusReadsTheBridgesStatusFile`, `status.TestWriteReadHealthy` | covered |
| Status file corrupt | not online, not revoked | — | — | `tui.TestHomeReadsEachRelayFailureFromTheStatusFile` | added |
| Status stale (no heartbeat for 90 s) | "● offline: last connected … ago: is the bridge running?" | — | — | `tui.TestHomeSaysWhetherTheBridgeRuns`, `status.TestWriteReadHealthy` | covered |
| Service not installed | "not yet: install it as a service (i)" | — | — | `tui.TestHomeSaysWhetherTheBridgeRuns`, `TestHomeFinishesAnInterruptedInstall` | covered |
| Service installed, run again by hand | — | refused | Only the service runs | `main.TestARunBesideTheRunningServiceIsRefused`, `TestTheServicesSettingsRestartItAndNeverRunHere` | covered |
| Started without an administrator | the setup, configure, install, uninstall and restart start again as one (UAC; sudo), with the same arguments and its exit code; declined, or no sudo: said, nothing changed; `status`, `run` and a container never ask | the service's copy never runs elevated, and is refused before asking | — | `main.TestWhichCommandsRunAsAnAdministrator`, `TestStartingAgainAsAnAdministrator`, `TestTheServiceCopyNeverRunsAsAnAdministrator`, `TestStatusReadsThePublicStatus` | fixed (the setup ran as the user, with an ordinary window's Home and a resume file for each change) |
| Revoked, and a new code wanted | Home: "Enter a new setup code" (n) beside "Remove the bridge" (r). The code enrolls (nothing saved yet), then "Review what it will share" lists each database and what Ask Chief may read there; Connect saves the new credential (databases, logins, choices kept) and restarts the service; Cancel saves nothing | restarts with the new credential | The admin confirms what the new bridge shares before it connects | `tui.TestARevokedBridgeTakesANewCodeKeepingItsDatabases`, `TestANewCodeCancelledSavesNothing`, `TestLiveReenrollKeepsTheDatabases` | fixed (was remove, then a fresh setup signing in to each SQL Server again) |
| Crash loop | Home: the crash loop in the heartbeat | waits longer before each start | — | `update.TestThreeUncleanEndsInTenMinutesAreACrashLoop` | covered |

## The gaps, decided

The gaps this matrix first found (skipped tests), as decided and fixed:

1. **Two copies of one bridge** (close 4000): the newest wins. The replaced
   copy says "another copy of this bridge is connected" (status file, log,
   Home, `askchief-bridge status`) and waits the longest reconnect backoff
   before trying again, so the two swap at most every few minutes, never in
   a tight loop.
2. **A configuration from a newer bridge** is read leniently: unknown fields
   are ignored, and kept when this version saves, so a rollback never loses
   a newer bridge's settings. (A mistyped field in a hand-edited file is no
   longer refused; `Validate` still refuses what the bridge can't run with.)
3. **A corrupt configuration** says "The bridge's settings at <path> can't
   be read: restore them, or remove the bridge and set it up again.", the
   decoder's words on a details line, in the terminal app, the CLI and the
   service's log.
4. **The service never overwrites the setup's saves** (nor the setup the
   service's): every save re-reads the file under a lock both take, and
   changes only the fields that writer changed (a three-way merge: the
   connections and granted objects item by item, by name; a removal beats a
   change; a login's password state merges as one unit), then reloads what
   it wrote. A connection whose type or sign-in came with a newer bridge is
   set aside (shown on Home, logged, kept in the file), not refused.
5. **A revoked bridge takes a new setup code** on Home, keeping its
   databases, logins and table choices, after the admin reviews what it will
   share. Removing it stays on offer.
6. **No catalog in the binary**: Ask Chief out of reach is an error ("Can't
   reach Ask Chief …"), and Enter tries again. Before enrollment (no token)
   there is no catalog: the bridge must be enrolled first.
