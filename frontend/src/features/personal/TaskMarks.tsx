import { memo, type CSSProperties } from 'react'
import { FolderClosed, NotebookPen, Star, Tags, X } from 'lucide-react'
import { Button, IconButton } from '@/components/ui/button'
import { emptyMark, toggleTag, type Catalog, type Label, type Mark } from './library'
import { setPersonalFilter, toggleFavorite, useOrganizer } from './library-store'

export function tint({ color }: Label) {
  return { '--mark-color': color } as CSSProperties
}

function markedLabels(catalog: Catalog, mark: Mark) {
  const category = catalog.categories.find(item => item.id === mark.category)
  const tags = catalog.tags.filter(item => mark.tags.includes(item.id))
  return { category, tags }
}

export const TaskBadges = memo(function TaskBadges({ id }: { id: string }) {
  const mark = useOrganizer(state => state.library.marks.get(id))
  const tags = useOrganizer(state => state.library.tags)
  const categories = useOrganizer(state => state.library.categories)
  if (!mark || !mark.category && !mark.tags.length) return null
  const labels = markedLabels({ tags, categories }, mark)
  const list = labels.category ? [labels.category, ...labels.tags] : labels.tags
  return <span className="personal-badges" title={list.map(label => label.name).join(' · ')}>
    {list.slice(0, 2).map(item => <span key={`${item === labels.category}:${item.id}`} style={tint(item)} className="personal-badge">
      {item === labels.category ? <FolderClosed size={11} /> : <i />}<span className="truncate">{item.name}</span>
    </span>)}
    {list.length > 2 && <small>+{list.length - 2}</small>}
  </span>
})

export const TaskMarks = memo(function TaskMarks({ id, name, onEdit, disabled }: {
  id: string; name: string; onEdit: (id: string) => void; disabled: boolean
}) {
  const mark = useOrganizer(state => state.library.marks.get(id) ?? emptyMark)
  return <div className="personal-tools" onClick={event => event.stopPropagation()}>
    <IconButton size="xs" aria-pressed={mark.favorite} disabled={disabled} className="personal-star"
      label={mark.favorite ? `取消收藏：${name}` : `收藏：${name}`} onClick={() => toggleFavorite(id)}>
      <Star size={15} fill={mark.favorite ? 'currentColor' : 'none'} />
    </IconButton>
    <IconButton size="xs" disabled={disabled} className="personal-tags" aria-haspopup="dialog" label={`标签与分类：${name}`}
      title={mark.note ? `任务备注：${mark.note}` : '编辑标签、分类与备注'}
      data-marked={!!(mark.category || mark.tags.length || mark.note)} onClick={() => onEdit(id)}>
      {mark.note ? <NotebookPen size={15} /> : <Tags size={15} />}
    </IconButton>
  </div>
})

export function AppliedFilters({ filter }: { filter: Mark }) {
  const library = useOrganizer(state => state.library)
  if (!filter.favorite && !filter.category && !filter.tags.length) return null
  const { category, tags } = markedLabels(library, filter)
  return <div className="personal-applied" role="group" aria-label="已应用的筛选条件">
    <div>
      {filter.favorite && <button type="button" aria-label="取消仅看收藏" onClick={() => setPersonalFilter({ ...filter, favorite: false })}>
        <Star size={12} fill="currentColor" />仅看收藏<X size={12} />
      </button>}
      {category && <button type="button" style={tint(category)} aria-label={`取消分类筛选：${category.name}`}
        onClick={() => setPersonalFilter({ ...filter, category: '' })}>
        <FolderClosed size={13} /><span className="truncate">{category.name}</span><X size={12} />
      </button>}
      {tags.map(item => <button type="button" key={item.id} style={tint(item)} aria-label={`取消标签筛选：${item.name}`}
        onClick={() => setPersonalFilter({ ...filter, tags: toggleTag(filter.tags, item.id) })}>
        <i /><span className="truncate">{item.name}</span><X size={12} />
      </button>)}
    </div>
    <Button variant="ghost" size="sm" onClick={() => setPersonalFilter(emptyMark)}>清除筛选</Button>
  </div>
}
