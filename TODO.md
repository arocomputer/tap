# TODO

What tap is for: one maintained MCP layer for every coding agent. Servers are configured and signed
in to once; each agent sees two small tools and finds the rest on demand. It should cost few tokens,
few round trips and few processes.

## Decided

- **Agents search tools themselves by now**, so "fewer tools in context" is not why tap exists. One
  list of servers, one sign-in, one policy and one checked call path for all of them is.
- **One daemon per user, `tap` as a thin relay.** A remote is the same daemon on another address.
- **Two tools, `search` and `call`.** Pinned tools are extra and opt-in.
- **No script runtime, no batch tool, no result references.** Harnesses with a script mode already
  fan out through it.
- **Word search, no model.** Look again only if a real catalog shows paraphrases being missed.
- **The agent owns approval; tap owns limits.** tap never asks; its policy holds whatever the agent
  allows.
- **Descriptions come from the server or its tools**, never from a list kept in tap. The user's own
  replace them.
- **A call is made once.** An unknown outcome is said to be unknown.

## Next

- [ ] Send the `resource` parameter when renewing a sign-in. The SDK sends it when signing in;
      renewal goes through `golang.org/x/oauth2`, which has no place for it (`internal/auth/auth.go`).
- [ ] Client ID metadata documents, which the 2026-07-28 revision prefers to registering a client.
      They need a public address for tap to be known by.
- [ ] `tap connect` for the other agents that `tap import` reads, Cursor and VS Code.
- [ ] Copilot has a setting like `anthropic/alwaysLoad`, `deferTools`; set it when connecting it.
- [ ] Listen for the newest protocol revision's change notices, so that lists of servers without a
      session stay current without asking.

## Not known

- How tap compares with an agent's own tool search on the same tasks. No independent study exists.
- Behavior on macOS beyond the tests in CI, and exact token counts per model.