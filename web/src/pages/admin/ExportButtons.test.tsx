import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { cleanup } from '@testing-library/react'
import { exportApi } from '@/lib/export'
import { downloadText } from '@/lib/download'
import { ExportButtons } from './ExportButtons'

vi.mock('@/lib/export', () => ({
  exportApi: { scores: vi.fn(), submissions: vi.fn(), audit: vi.fn() },
}))
vi.mock('@/lib/download', () => ({ downloadText: vi.fn() }))

describe('ExportButtons', () => {
  afterEach(cleanup)

  it('downloads scores as CSV', async () => {
    vi.mocked(exportApi.scores).mockResolvedValue('rank,team\n1,Blue\n')
    render(<ExportButtons eventId={7} />)
    fireEvent.click(screen.getByRole('button', { name: '导出成绩' }))
    await waitFor(() => expect(exportApi.scores).toHaveBeenCalledWith(7))
    expect(downloadText).toHaveBeenCalledWith('scores-7.csv', 'rank,team\n1,Blue\n')
  })

  it('shows the backend error when export fails', async () => {
    vi.mocked(exportApi.audit).mockRejectedValue(new Error('服务器错误'))
    render(<ExportButtons eventId={7} />)
    fireEvent.click(screen.getByRole('button', { name: '导出审计' }))
    expect(await screen.findByText('服务器错误')).toBeInTheDocument()
  })
})
