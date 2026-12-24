import { useEffect, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight, LoaderCircle, ZoomIn, ZoomOut } from 'lucide-react'
import type { PDFDocumentLoadingTask, PDFDocumentProxy, PDFPageProxy, RenderTask } from 'pdfjs-dist'
import { IconButton } from '@/components/ui/button'

interface Props { bytes: Uint8Array<ArrayBuffer>; onFailure: () => void }

// Use the bundled parser and its worker only on demand. No PDF viewer,
// navigation, annotation layer, script sandbox or document-provided URL.
export function PDFPreview({ bytes, onFailure }: Props) {
  const [doc, setDoc] = useState<PDFDocumentProxy>()
  const [page, setPage] = useState(1)
  const [zoomed, setZoomed] = useState(false)
  const [rendered, setRendered] = useState(0)
  const canvas = useRef<HTMLCanvasElement>(null)
  const loading = rendered !== page

  useEffect(() => {
    let active = true
    let job: PDFDocumentLoadingTask | undefined
    async function open() {
      // The legacy bundle also works on WebViews without the newest Map methods.
      const [pdf, worker] = await Promise.all([
        import('pdfjs-dist/legacy/build/pdf.mjs'), import('pdfjs-dist/legacy/build/pdf.worker.min.mjs?url'),
      ])
      if (!active) return
      pdf.GlobalWorkerOptions.workerSrc = worker.default
      job = pdf.getDocument({
        data: bytes.slice(), enableXfa: false, useWorkerFetch: false, useWasm: false,
        disableAutoFetch: true, disableStream: true, disableRange: true, verbosity: 0,
        maxImageSize: 12_000_000, canvasMaxAreaInBytes: 24 << 20,
      })
      const result = await job.promise
      if (active) setDoc(result)
    }
    void open().catch(() => { if (active) onFailure() })
    return () => {
      active = false
      void job?.destroy().catch(() => {})
    }
  }, [bytes, onFailure])

  useEffect(() => {
    if (!loading) return
    const timer = window.setTimeout(onFailure, 15_000)
    return () => window.clearTimeout(timer)
  }, [loading, onFailure])

  useEffect(() => {
    if (!doc) return
    let active = true
    let current: PDFPageProxy | undefined
    let job: RenderTask | undefined
    async function render(file: PDFDocumentProxy) {
      const sheet = await file.getPage(page)
      const target = canvas.current
      if (!active || !target) return
      current = sheet
      const natural = sheet.getViewport({ scale: 1 })
      const scale = Math.min(1280 / natural.width, 1800 / natural.height, 4)
      const viewport = sheet.getViewport({ scale })
      if (!(viewport.width > 0 && viewport.width <= 1281 && viewport.height > 0 && viewport.height <= 1801)) {
        onFailure()
        return
      }
      target.width = Math.ceil(viewport.width)
      target.height = Math.ceil(viewport.height)
      job = sheet.render({ canvas: target, viewport, annotationMode: 0 }) // AnnotationMode.DISABLE
      await job.promise
      if (active) setRendered(page)
    }
    void render(doc).catch(() => { if (active) onFailure() })
    return () => {
      active = false
      job?.cancel()
      current?.cleanup()
    }
  }, [doc, page, onFailure])

  return <>
    <div className="reader-paper" key={page} data-zoomed={zoomed} tabIndex={0} aria-busy={loading}>
      {loading && <p className="video-preview-note" role="status"><LoaderCircle size={14} className="motion-safe:animate-spin" />正在渲染页面…</p>}
      <canvas ref={canvas} hidden={loading} aria-label={`PDF 第 ${page} 页`} />
    </div>
    {doc && <div className="reader-controls">
      <IconButton size="xs" label="上一页" disabled={loading || page <= 1} onClick={() => setPage(page - 1)}><ChevronLeft size={15} /></IconButton>
      <span className="reader-counter" aria-live="polite">{page} / {doc.numPages}</span>
      <IconButton size="xs" label="下一页" disabled={loading || page >= doc.numPages} onClick={() => setPage(page + 1)}><ChevronRight size={15} /></IconButton>
      <IconButton size="xs" className="ml-auto" label={zoomed ? '适应宽度' : '放大页面'} onClick={() => setZoomed(!zoomed)}>
        {zoomed ? <ZoomOut size={15} /> : <ZoomIn size={15} />}
      </IconButton>
    </div>}
  </>
}
