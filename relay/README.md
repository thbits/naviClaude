# naviClaude stats relay

A small Cloudflare Worker at `stats.nullflix.uk`. It takes the daily usage report from naviClaude (`POST /v1/report`),
drops every field, name and value it does not know, and passes the rest to PostHog EU. It does not log anything or pass
on the sender's IP address. It makes up a new ID for every report, so no ID links two reports. An unusual mix of version,
system and settings could still stand out.

| Answer | When |
|---|---|
| 204 | stored |
| 400 | not a valid report |
| 404 | any other path or method |
| 413 | larger than 4096 bytes |
| 502 | PostHog did not take it within 2 seconds |

## Names

`names.json` lists the agents, features, settings and errors that are accepted. Only ever add names: old versions of
naviClaude keep sending theirs. Deploy the relay before releasing a version that sends a new name, or it is dropped.

## Test

From the repository root, with no install needed:

```sh
node --test relay/test/*.test.js
```

## Deploy

From this directory, logged in to the Cloudflare account that holds `nullflix.uk`:

```sh
npx wrangler@4.177.0 deploy
npx wrangler@4.177.0 secret put POSTHOG_TOKEN   # first time only: the PostHog project token
```
