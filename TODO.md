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

- [ ] `tap connect cursor`, once Cursor has a command that adds a server. Until then its config is
      edited by hand; tap writes no agent's config itself.
- [ ] `tap connect copilot` with `deferTools`, once `copilot mcp add` can set it.

## Not known

- How tap compares with an agent's own tool search on the same tasks. No independent study exists.
- Sign-in with a real provider that looks clients up instead of registering them; the tests use a
  stand-in. It needs `https://aro.computer/tap/client.json` to be live.