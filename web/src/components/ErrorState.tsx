import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'

type ErrorStateProps = {
  title?: string
  message: string
  onRetry: () => void
  retrying?: boolean
}

export function ErrorState({
  title = '加载失败',
  message,
  onRetry,
  retrying = false,
}: ErrorStateProps) {
  return (
    <Card className="mx-auto w-full max-w-md">
      <CardHeader>
        <CardTitle>{title}</CardTitle>
      </CardHeader>
      <CardContent className="space-y-4">
        <p className="text-sm text-red-400">{message}</p>
        <Button onClick={onRetry} disabled={retrying}>
          {retrying ? '正在重试…' : '重试'}
        </Button>
      </CardContent>
    </Card>
  )
}
