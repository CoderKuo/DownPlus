import { definePlugin } from '@downplus/sdk'

export default definePlugin({
  process(ctx, file) {
    const name = file.name.trim().replace(/\s+/g, ' ')
    const { kind } = ctx.media.inspect(name)
    const groups = {
      video: 'Videos', audio: 'Music', image: 'Images', document: 'Documents',
      archive: 'Archives', other: 'Other',
    }
    return { name, category: groups[kind] }
  },
})
