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

  it('writes exactly one UTF-8 BOM into the blob', async () => {
    const { createObjectURL } = mockObjectURL()
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {})

    downloadText('plain.csv', 'username,password\n')
    downloadText('bom.csv', '\uFEFFusername,password\n')

    const bytesOf = async (call: number) => {
      const blob = createObjectURL.mock.calls[call]?.[0] as Blob
      return Array.from(new Uint8Array(await blob.arrayBuffer()))
    }
    const bom = [0xef, 0xbb, 0xbf]
    const plain = await bytesOf(0)
    // BOM 必须以字节形式落进 Blob；Blob.text() 按编码规范会剥掉开头 BOM，
    // 所以这里直接检查字节。
    expect(plain.slice(0, 3)).toEqual(bom)
    const prefixed = await bytesOf(1)
    expect(prefixed.slice(0, 3)).toEqual(bom)
    // 已经有 BOM 的输入不能再补一个：整个 Blob 里只应出现一次 BOM。
    const bomCount = prefixed.filter(
      (_, i) => prefixed[i] === 0xef && prefixed[i + 1] === 0xbb && prefixed[i + 2] === 0xbf,
    ).length
    expect(bomCount).toBe(1)
  })
})

describe('ensureBOM', () => {
  it('prefixes text that has no BOM and leaves existing BOMs alone', () => {
    expect(ensureBOM('a,b')).toBe('\uFEFFa,b')
    expect(ensureBOM('\uFEFFa,b')).toBe('\uFEFFa,b')
  })
})
