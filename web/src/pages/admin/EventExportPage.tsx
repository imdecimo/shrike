import { useEventContext } from '@/components/admin/EventContext'
import { ExportButtons } from './ExportButtons'

export function EventExportPage() {
  const { event } = useEventContext()

  return (
    <section className="space-y-4">
      <h2 className="text-lg font-semibold">导出</h2>
      <div className="space-y-3 rounded-xl border border-white/10 bg-slate-900/60 p-6">
        <ExportButtons eventId={event.id} />
        <p className="text-sm text-slate-400">
          导出的成绩、提交与审计记录均为 UTF-8 编码的 CSV 文件，可直接用表格软件打开。导出只读取当前数据，不会修改赛事状态。
        </p>
      </div>
    </section>
  )
}
