import { Button } from '@/components/ui/button'

function copyText(text: string) {
  try {
    void navigator.clipboard?.writeText(text).catch(() => {})
  } catch {
    // Clipboard access is unavailable (insecure context or old browser); the
    // text stays visible so it can still be selected manually.
  }
}

export function CopyButton({ text, label }: { text: string; label: string }) {
  return (
    <Button
      type="button"
      size="xs"
      variant="outline"
      aria-label={label}
      onClick={() => copyText(text)}
    >
      复制
    </Button>
  )
}
