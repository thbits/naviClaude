[Docs index](README.md)

# Remote

Open naviClaude on your phone: the same sessions as the dashboard, in a browser, from anywhere.

- [Open it](#open-it)
- [On the phone](#on-the-phone)
- [What it exposes](#what-it-exposes)
- [How it is protected](#how-it-is-protected)
- [Stop it](#stop-it)
- [The address stays the same](#the-address-stays-the-same)
- [From a script](#from-a-script)
- [What runs, and where its files are](#what-runs-and-where-its-files-are)

## Open it

Press `R` in the dashboard. A popup brings the connection up and shows a QR code; scan it with the phone's camera, tap **Connect this device**, and press `y` here when both show the same number.

The connection goes through [OpenTunnel](https://github.com/anomalyco/opentunnel). If you have it installed (on `PATH` or in `~/.local/bin`), naviClaude uses yours. If not, the first `R` downloads it from its GitHub releases (3 MB): the exact version this naviClaude was tested with, run only when its checksum matches. An update of naviClaude brings the version it needs the same way; when that cannot be downloaded, the one you have goes on working. When the first download fails, the popup says why and shows how to install it yourself:

```sh
brew install anomalyco/tap/opentunnel
```

The first time, OpenTunnel creates your tunnel and its certificate, which takes about half a minute; the popup names each step. After that `R` takes a second: it starts what is not running, restarts what went down, and just shows the code when everything is up. You can close the popup while it works. A start that fails, or that you give up (`x`, `Ctrl+C` on `naviclaude remote start`, quitting the dashboard), stops what it had started, so nothing comes up by itself later when the network is back. After you update naviClaude, `R` restarts a web server left from the version before, so the phone gets the new page.

`R` is the default key, shown in the bottom bar as `R remote`. Change it under `keys` in `~/.config/naviclaude/config.yaml` (`remote: "P"`); the bar follows. If your config already had `R` on another action, that action keeps it and the remote has no key: nothing opens by accident. Give it one under `keys` (`remote: "P"`), or use `naviclaude remote start`. `remote: none` leaves it without a key on purpose.

While the tunnel is open, the bottom right of the screen says `● tunnel open`, left of the version. It says `◌ tunnel starting` while it comes up and `● tunnel down` when you left it open and it stopped working: `R` opens it again. Once you close it with `x`, nothing is shown. Clicking the mark opens the popup. On a narrow terminal the key hints go before the mark does.

| Key in the popup | Action |
|---|---|
| `x` | Stop the tunnel and the web server |
| `d` | The devices that can sign in, and when each was last used: a number signs one out, `a` all of them (asks for `y`) |
| `c` | Copy a link that adds one device, once, within ten minutes, for a device that cannot scan |
| `h` | Check the connection from end to end, and say which part fails |
| `Enter` | Try again, or open it again after `x` |
| `Esc` / `R` | Close the popup; the connection stays as it is |

Before it says open, naviClaude asks for its own page once through the public address, so the name, the relay, the route and the certificate are all known to work. Until that answers the popup stays on "starting" and says what it waits for. If this computer's network stands in the way of that one request (a filter, a proxy with a certificate of its own), the code is shown all the same, with a line saying the address could not be checked from here. A tunnel unused for about five months has let its certificate lapse: the popup then says it is being renewed, which takes a minute or two.

The mark in the bottom bar is about this computer's side only: the web server answers and OpenTunnel says it is connected. **`h`** (or `naviclaude remote check`) tries the whole way, out to your public address and back. When that fails it also asks OpenTunnel's own health page, `https://opentunnel.xyz/health`, which tells an outage of theirs from a fault here. It runs only when you ask.

**A new device** asks for your fingerprint, face or screen lock, makes a key of its own and shows a number. The popup shows the same number and asks: `y` lets it in, `n` turns it away. With the popup closed, the bottom bar says that a device asks. That is once per device; after it, the phone signs in by itself.

**It comes back by itself.** If the tunnel was open when you last used naviClaude, it is opened again when naviClaude starts, at the same address, after a reboot too. `x` ends that until you press `R` again. An address that could not be kept is never replaced by itself.

Beside the code the popup also says:

- which devices are using it now.
- on a Mac, that it stays awake while this is open. Asleep, the Mac drops the tunnel, so naviClaude runs `caffeinate -s` for as long as its web server runs. That holds the Mac awake on mains power only; on battery it sleeps as usual and the tunnel is back a second or two after it wakes. It ends with the web server, so it never outlives the tunnel.

The code is drawn dark on light whatever your theme, with its margin, so that a camera reads it. It needs a terminal of about 47 columns by 29 rows; on a smaller one the popup says how big it must be and offers `c` instead.

## On the phone

The list is the dashboard's: the same groups, order, folds and marks, and a fold on either side shows on the other. A session in grouped tmux sessions is listed once, under the first of them. The magnifier searches open and closed sessions. The ring beside it is how much of the 5-hour limit is used; tap it for every limit of the account, the weekly ones and paid extra usage included, with when each resets. The numbers are the dashboard's, refreshed while the page is open, and `usage_line: false` hides the ring as well. In a session:

- **Send while Claude works.** The message is queued; **Take back** returns it to the box as long as Claude has not read it.
- **Photos and files** (`+`). They are saved in naviClaude's cache folder on this computer (`~/Library/Caches/naviclaude/uploads/` on a Mac), readable only by you, and Claude reads them without asking. Files there older than 30 days are deleted.
- **`/`** lists the commands that work from a phone, with your own commands and skills. Commands that open a screen in the terminal are left out.
- **Suggested next message.** When Claude Code offers one in the terminal, it shows dimmed in the message box here too, a few seconds after the reply. Tap the arrow at the end of its line (or press Tab on a keyboard) to take it, then change it or send it. It goes away when you type. Claude Code makes one suggestion at most and often none, for example in plan mode or near a usage limit; its own **Prompt suggestions** setting in `/config` turns them off.
- **Mode and model**, the two buttons under the text. A model or effort you choose also becomes Claude Code's default for new sessions, as `/model` does in the terminal, and can only be changed while Claude is not working. Bypass permissions cannot be turned on from the phone.
- **`+57 -4`** opens the files the session changed, each with its diff.
- **`•••`** is the dashboard's right-click menu: rename, pin, set as unread, move to another tmux session, copy the id, path or branch to the phone, open the session, its folder or your editor on the computer's own screen, kill. A closed session offers resume, resume as a copy, and the same copy and open actions.
- **New session** asks for a folder and a tmux session: one you have, or **New…** with a name of its own.
- **Agents and shells** are at the bottom. Tap an agent to read it and write to it.

**Notifications.** The bell on the list tells the phone when Claude needs an answer, when it finishes, or both. On an iPhone the page must be on the home screen first (Share, then **Add to Home Screen**), and the bell tapped there. They come from the same hooks as the dashboard's own notifications, so they need those hooks installed and notifications on, and they come only while you work from the web: for a session you last messaged, answered or started from the page, as long as you have not used the terminal since. What happens while you are at the terminal is not sent later. A session you have open on the phone, or any of them while it shows the list, stays quiet on that phone. The terminal is told apart by tmux, best with `set -g focus-events on`. An icon says what it is about (approval, question, plan, finished, failed), and swiping down on it shows the whole command or question, or more of the reply. On Android they have buttons: **Allow** (this once) or **Deny** for a permission, the choices of a question with two, **Reply…** for any other question or as your next message, **Mark as read**. A prompt too long to read in a notification, a plan and a question that takes several answers have only **Open**. The buttons work without unlocking the page, each once, for 15 minutes and for that session only: whoever holds the phone could press them, so the bell can turn them off, and can keep what is said off your lock screen. iPhones show no buttons. A new tunnel address ends the notifications of the old one; the page then offers to turn them on again. A message names the session and what it asks; it is encrypted for your phone, and passes through Apple's, Google's or Mozilla's push service.

## What it exposes

Whoever is signed in can do, from the browser, what you do in the dashboard:

- see every session: its name, project, directory, branch, status and what it is doing
- read each session's conversation, its subagents, and the output of its background shells
- type into a session, send it files, change its mode and model, interrupt it, and answer its questions and permission requests
- start, resume, rename, pin, move and kill sessions, and open their folder in the editor or file manager of this computer

That is control of your agents, and through them of whatever they may do on this computer. Say yes only to devices that are yours.

## How it is protected

- **Each device has a key of its own.** The code on screen works once, for ten minutes, and only introduces a device. The device's browser makes a private key that it will sign with but not hand out, to the page included, and this computer keeps the public half. To sign in, the device signs a fresh challenge and gets a session of 12 hours in a cookie that scripts cannot read; the next session is opened the same way, without you noticing. So a photo of an old code is worth nothing, a stolen cookie soon ends, and there is no password to copy.
- **You say yes to each device,** by a number shown on both sides, so a photographed code is not enough. An iPhone keeps a home-screen app apart from Safari, so the app asks once too: open it soon after adding it, since its code lasts a day, and if it ever says 404, delete the icon and add it again; it is signed out together with the browser it was added from.
- **It opens with your fingerprint, face or screen lock.** The phone asks after five minutes in which you did not touch the page, on Android and iPhone alike, and this computer checks the answer; it cannot be skipped on the page. It is a passkey, so naviClaude never sees a fingerprint or a PIN. A device without a screen lock can still be let in, but the question on your computer says so, and the list shows `no lock`.
- **You can take it back.** `d` in the popup, or `naviclaude remote remove`, signs a device out at once, with its notifications. A device not used for 30 days is signed out by itself.
- **Strangers find nothing.** Whoever opens the address without a device you allowed, or a code that is still good, gets a plain `404 Not Found` for everything, with no word of naviClaude. The address itself is no secret: its second part is in public certificate logs, and every network the phone uses can see all of it.
- **Encrypted up to this computer.** OpenTunnel only relays the connection. The certificate's private key stays here, so what passes through it cannot be read or changed on the way. You do trust OpenTunnel with the name: `opentunnel.xyz` is theirs, so whoever controls it could get another certificate for your address and put a page of their own there. The other exception is a network that opens encrypted connections on devices it manages, such as a company VPN or proxy with its own certificate installed: on such a device, whoever runs it can read the page like any other site.
- **Nothing listens on your network.** The web server accepts connections from this computer only (`127.0.0.1`); the tunnel is the one way in.
- **It opens only once you did.** naviClaude opens the tunnel when you press `R`, and again when naviClaude starts if you left it open. It never registers a login service, so after a reboot nothing is reachable until naviClaude runs.

If a phone is lost, press `d` in the popup and sign it out. On an iPhone, add the page to the home screen: Safari may clear a site's data, the key with it, after a week without a visit, and then the phone has to scan again.

## Stop it

Press `R`, then `x` (or click **stop tunnel**). Both processes end, the route to the web server is taken out of OpenTunnel's file, and nothing on this computer can be reached from outside. The address and the key are remembered, so opening it again later needs no new scan on a phone that is still signed in. If you quit right after `x`, naviClaude finishes closing first.

Quitting naviClaude does **not** stop it: the connection is meant to work while the dashboard is closed, and the mark is back the next time you open naviClaude. From a shell, `naviclaude remote stop` does the same as `x`.

naviClaude stops its own processes, also when it has lost its record of them: it finds the web server through its route and the tunnel service through OpenTunnel. A service of the `naviclaude` profile that you started yourself, with `opentunnel --profile naviclaude up` (which registers it to start at login) or in a terminal, is yours: naviClaude stops its web server, takes the route out, and says that your service still runs instead of calling it closed. `opentunnel --profile naviclaude down` ends it.

The `naviclaude` profile is naviClaude's own. On every start and stop it drops the routes of that profile that have a name naviClaude made (`naviclaude-` and 8 random characters, or 16 random characters from older versions) and lead to a port of this computer where nothing answers, so that a stale route cannot serve whatever opens that port later. Routes you named yourself are left alone. To give up the tunnel and its address for good: `opentunnel --profile naviclaude delete --yes`.

## The address stays the same

A phone keeps its sign-in, and a page saved to its home screen keeps working, only while the address is the same. The address is `https://<route>.<host>`, two names that are each made once:

| Part | Made by | Kept in |
|---|---|---|
| `<host>`, as in `abcdefghijkl.opentunnel.xyz` | OpenTunnel, at random, when the tunnel is created. It cannot be chosen | `~/.local/share/opentunnel/naviclaude/` (`$XDG_DATA_HOME` if set): `tunnel.json`, `token`, `private-key.pem`, `certificate.pem`, `chain.pem` |
| `<route>`, as in `naviclaude-k7m2qxad` | naviClaude, the first time: its name and 8 random characters, so that the address cannot be guessed. One made by an older version is 16 random characters, and stays | `~/.config/naviclaude/remote-address.json`, with the host; a copy lies in the tunnel's own folder, so losing `~/.config/naviclaude` does not change it |

**What does not change it:** closing and opening, quitting, a reboot, sleep, another network, a port other than 8377, updating naviClaude or OpenTunnel, weeks or months unused (the tunnel does not expire; only its certificate lapses and is renewed on the next use), losing `remote.json`, a route added by hand to the same port, `opentunnel --profile naviclaude down`.

**What would change it,** and what naviClaude does then: it never takes a new address by itself. When the host on record is not the tunnel OpenTunnel has, it does not open, says why, and waits for you:

- The tunnel's folder is gone, or not where OpenTunnel looks (deleted, a Mac restored without it, another `HOME` or `XDG_DATA_HOME`, a new Mac). Put the folder back and try again to keep the address.
- OpenTunnel has another tunnel under the profile. Put the files of the old one back.
- OpenTunnel answers that the tunnel no longer exists (`bad_token`): it was deleted, for example with `opentunnel --profile naviclaude delete --yes` here or on a computer that shared its files. That address is gone for good.

**To change the name yourself,** for one that starts with `naviclaude-` or because the old one got around: `naviclaude remote start --new-name`. The host stays, the old address stops answering, and every phone has to scan the new code, add the page to its home screen and turn on notifications again. If it fails half way, the old name stays.

When the old address cannot be kept, to go on with a new one, press `a` in the popup, or run `naviclaude remote start --new-address`. Every phone then has to scan the new code. For a tunnel that no longer exists, naviClaude first has OpenTunnel remove its files, which is the only way it will make a new one.

If `remote-address.json` cannot be read, naviClaude says so and opens nothing; mend it, or delete it to go on with the address OpenTunnel has now.

**Back it up, or move it to a new Mac.** There is no export command; it is a copy of files to the same paths:

| File | Secret? | Why |
|---|---|---|
| `~/.local/share/opentunnel/naviclaude/token` | **Yes** | Whoever holds it owns the host: can serve it or delete it. It cannot be issued again |
| `~/.local/share/opentunnel/naviclaude/private-key.pem` | **Yes** | The key of the host's certificate |
| the other three files of that folder | No | The certificate is public; `tunnel.json` names the host, which is in public certificate logs |
| `~/.config/naviclaude/remote-address.json` | Private | The route name, which is in no public log and should stay out of them |
| `~/.config/naviclaude/web-devices.json` | Private | The devices that can sign in: names and public keys. Copy it too, and the phones stay signed in |

Close the tunnel on the old Mac first (`x`): two computers serving one address at once take turns failing. Time Machine covers all of these files. Do not commit them: if your `~/.config/naviclaude` is part of a dotfiles repository, ignore `web-*`, `remote*.json` and `remote.lock`.

## From a script

```sh
naviclaude remote status        # "open https://…", "closed", "down: …", or that a service of your own runs; exit 0 only when open
naviclaude remote check         # tries the public address from here, says which part fails; exit 0 only when it answers
naviclaude remote start         # opens it, prints the address (steps go to stderr)
naviclaude remote start --link  # prints a link that adds one device, once, within ten minutes
naviclaude remote devices        # who can sign in, and who asks to
naviclaude remote allow 47       # lets in the device that shows 47
naviclaude remote remove <id>    # signs a device out; "all" for every one
naviclaude remote start --new-address  # only when the old address cannot be kept: see above
naviclaude remote start --new-name     # a new name for the address; every phone has to scan again
naviclaude remote stop          # closes it
```

## What runs, and where its files are

| What | Where |
|---|---|
| The web server | `naviclaude serve --addr 127.0.0.1:8377`; another free port when 8377 is taken |
| The tunnel service | `opentunnel --profile naviclaude serve`; the profile keeps it apart from tunnels of your own |
| The OpenTunnel it downloaded, if you had none | `~/.local/share/naviclaude/opentunnel/<version>/opentunnel` (`$XDG_DATA_HOME` if set). It is not on your `PATH`: for the `opentunnel` commands on this page, use this full path. Uninstalling naviClaude leaves it; delete the folder |
| The devices that can sign in | `~/.config/naviclaude/web-devices.json` |
| The route to the web server | `~/.config/opentunnel/naviclaude.toml` (`$XDG_CONFIG_HOME` if set) |
| The address the phones know | `~/.config/naviclaude/remote-address.json`: host and route name, readable only by you |
| What was started | `~/.config/naviclaude/remote.json`, beside the key, readable only by you |
| Holding the Mac awake | `caffeinate -s -w <pid of the web server>`, macOS only |
| Both logs | `remote-server.log` and `remote-tunnel.log` in `naviclaude/` under your user cache dir (`~/Library/Caches` on macOS), readable only by you. The tunnel logs every connection, so a log past 4 MB is cut down to its last 256 KB whenever a dashboard or `naviclaude remote` looks at the connection |

Two naviClaudes pressing `R` at once start one of each: the second waits for the first and shows the same code.
