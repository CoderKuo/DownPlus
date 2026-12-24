import { definePlugin, type Context, type PluginURL } from '@downplus/sdk'

// Preserve the version when present. Do not propagate page queries or fragments.
function paper(_ctx: Context, url: PluginURL) {
  const id = url.pathname.slice('/abs/'.length)
  if (!/^(?:\d{4}\.\d{4,5}|[a-zA-Z.-]+\/\d{7})(?:v[1-9]\d*)?$/.test(id) || id.includes('..') || id.startsWith('.')) {
    throw new Error('Invalid arXiv identifier')
  }
  return {
    type: 'document',
    title: `arXiv ${id.replace('/', '-')}`,
    formats: [{ quality: 'PDF', extension: 'pdf', url: `https://arxiv.org/pdf/${id}`, size: 0 }],
  }
}

export default definePlugin({ resolve: paper, refresh: paper })
