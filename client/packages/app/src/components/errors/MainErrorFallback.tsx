import { Button } from '@/components/ui/button';

/** 根错误边界的兜底页：界面出错时给出重新加载的出口，不留白屏。 */
export function MainErrorFallback({ error }: { error: unknown }) {
  return (
    <div
      role="alert"
      className="flex h-dvh flex-col items-center justify-center gap-3 p-6 text-center"
    >
      <p className="text-lg font-medium">页面渲染异常</p>
      <p className="max-w-md text-sm break-words text-muted-foreground">
        {error instanceof Error ? error.message : String(error)}
      </p>
      <Button
        variant="outline"
        onClick={() => {
          location.reload();
        }}
      >
        重新加载
      </Button>
    </div>
  );
}
