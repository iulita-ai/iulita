<script setup lang="ts">
import { computed } from 'vue'
import MarkdownIt from 'markdown-it'

const props = defineProps<{ text: string }>()
// Disable raw HTML and remote image requests in model-supplied Markdown.
const markdown: InstanceType<typeof MarkdownIt> = new MarkdownIt({
  html: false,
  breaks: true,
  highlight(source, language): string {
    if (language !== 'diff' && language !== 'patch') return ''
    const lines = source.split('\n').map(line => {
      const cls = line.startsWith('+') && !line.startsWith('+++') ? 'diff-add'
        : line.startsWith('-') && !line.startsWith('---') ? 'diff-remove' : 'diff-context'
      return `<span class="${cls}">${markdown.utils.escapeHtml(line)}</span>`
    })
    return `<pre class="code-diff" dir="ltr"><code>${lines.join('\n')}</code></pre>`
  },
}).disable('image')
const rendered = computed(() => markdown.render(props.text))
</script>

<template>
  <div class="chat-markdown" dir="auto" v-html="rendered"></div>
</template>

<style>
.chat-markdown { overflow-wrap: anywhere; }
.chat-markdown > :first-child { margin-block-start: 0; }
.chat-markdown > :last-child { margin-block-end: 0; }
.chat-markdown pre { overflow: auto; padding: 14px; background: var(--ws-panel); border: 1px solid var(--ws-divider); border-radius: 8px; }
.chat-markdown pre code { white-space: pre; }
.chat-markdown .code-diff .diff-add { background:var(--ws-diff-add); }
.chat-markdown .code-diff .diff-remove { background:var(--ws-diff-remove); }
.chat-markdown .code-diff span { display:inline-block; min-width:100%; }
.chat-markdown a { color: var(--ws-accent-text); }
.chat-markdown table { display: block; overflow: auto; }
.chat-markdown th, .chat-markdown td { padding: .25em .6em; border: 1px solid var(--ws-divider); }
</style>
