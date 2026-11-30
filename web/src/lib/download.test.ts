import { afterEach, describe, expect, it, vi } from 'vitest'
import { downloadText, ensureBOM } from './download'

afterEach(() => {
  vi.restoreAllMocks()
  vi.useRealTimers()
  Reflect.deleteProperty(URL, 'createObjectURL')
  Reflect.deleteProperty(URL, 'revokeObjectURL')
})

function mockObjectURL() {
  const createObjectURL = vi.fn((_blob: Blob) => 'blob:download')
  const revokeObjectURL = vi.fn()
  Object.defineProperty(URL, 'createObjectURL', {
    configurable: true,
    writable: true,
    value: createObjectURL,
  })
  Object.defineProperty(URL, 'revokeObjectURL', {
    configurable: true,
    writable: true,
    value: revokeObjectURL,
  })
  return { createObjectURL, revokeObjectURL }
}

describe('downloadText', () => {
  it('clicks a temporary anchor and revokes the object URL afterwards', () => {
    vi.useFakeTimers()
    const { createObjectURL, revokeObjectURL } = mockObjectURL()
    const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    downloadText('credentials.csv', 'username,password\n')

    expect(createObjectURL).toHaveBeenCalledTimes(1)
    const blob = createObjectURL.mock.calls[0]?.[0] as Blob
    expect(blob.type).toBe('text/csv;charset=utf-8')
    expect(click).toHaveBeenCalledTimes(1)

    const anchor = click.mock.instances[0] as HTMLAnchorElement
    expect(anchor.download).toBe('credentials.csv')
    expect(anchor.href).toBe('blob:download')
    // 点击后立即移出 DOM，避免残留空节点。
    expect(document.body.contains(anchor)).toBe(false)
    // revoke 必须延后：同步 revoke 会让真实浏览器取消下载。
    expect(revokeObjectURL).not.toHaveBeenCalled()

    vi.runAllTimers()

    expect(revokeObjectURL).toHaveBeenCalledWith('blob:download')
  })
})

describe('ensureBOM', () => {
  it('prefixes text that has no BOM and leaves existing BOMs alone', () => {
    expect(ensureBOM('a,b')).toBe('\uFEFFa,b')
    expect(ensureBOM('\uFEFFa,b')).toBe('\uFEFFa,b')
  })
})
