---
name: insights
description: View and manage synthesized insights from memory
capabilities:
  - memory
config_keys:
  - skills.insights.enabled
  - skills.insights.interval
  - skills.insights.model
  - skills.insights.system_prompt
---

Use list_insights for observations grounded in the current owner's conversations. Respect the output limit. If the owner has no observations, report that. An observation about a topic does not establish a biographical fact.
