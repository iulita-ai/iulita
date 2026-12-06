---
name: websearch
description: Search the public web using the configured providers
capabilities:
  - web
config_keys:
  - skills.web.api_key
  - skills.web.kagi_api_key
  - skills.web.exa_enabled
  - skills.web.system_prompt
secret_keys:
  - skills.web.api_key
  - skills.web.kagi_api_key
---

Use websearch for current events, prices, weather, and other real-time information.
Use webfetch to read specific URLs when you need the full content of a page.
