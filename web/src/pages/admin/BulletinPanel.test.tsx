import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { BulletinPanel } from './BulletinPanel'

const draft = {
  id: 1, event_id: 7, title: '维护通知', body: '十分钟后开始', severity: 'warning' as const,
  published_at: null, created_at: '', updated_at: '',
}

describe('BulletinPanel', () => {
  beforeEach(cleanup)

  it('creates a published bulletin', () => {
    const onCreate = vi.fn()
    render(
      <BulletinPanel bulletins={[]} canWrite pending={false}
        onCreate={onCreate} onUpdate={() => {}} onPublish={() => {}} onDelete={() => {}} />,
    )
    fireEvent.change(screen.getByLabelText('标题'), { target: { value: '开赛' } })
    fireEvent.change(screen.getByLabelText('内容'), { target: { value: '五分钟后开始' } })
    fireEvent.change(screen.getByLabelText('级别'), { target: { value: 'critical' } })
    fireEvent.click(screen.getByLabelText('创建后立即发布'))
    fireEvent.click(screen.getByRole('button', { name: '新建公告' }))
    expect(onCreate).toHaveBeenCalledWith({
      title: '开赛', body: '五分钟后开始', severity: 'critical', published: true,
    })
  })

  it('publishes a draft', () => {
    const onPublish = vi.fn()
    render(
      <BulletinPanel bulletins={[draft]} canWrite pending={false}
        onCreate={() => {}} onUpdate={() => {}} onPublish={onPublish} onDelete={() => {}} />,
    )
    fireEvent.click(screen.getByRole('button', { name: '发布' }))
    expect(onPublish).toHaveBeenCalledWith(1)
  })

  it('hides write controls for referees', () => {
    render(
      <BulletinPanel bulletins={[draft]} canWrite={false} pending={false}
        onCreate={() => {}} onUpdate={() => {}} onPublish={() => {}} onDelete={() => {}} />,
    )
    expect(screen.queryByRole('button', { name: '新建公告' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: '发布' })).not.toBeInTheDocument()
  })
})
