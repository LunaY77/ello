import { useId, useState } from 'react';

import { Button } from '@/components/ui/button';
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';

/** 没有系统目录选择时输入执行目录的绝对路径。 */
export function PathPrompt({
  initial,
  onDone,
}: {
  initial: string;
  onDone(path: string | null): void;
}) {
  const [value, setValue] = useState(initial);
  const id = useId();
  const valid = value.trim().startsWith('/');
  return (
    <Dialog open onOpenChange={(open) => !open && onDone(null)}>
      <DialogContent className="max-w-md">
        <DialogHeader>
          <DialogTitle>执行目录</DialogTitle>
          <DialogDescription>
            新会话在这个目录中读写文件、运行命令。
          </DialogDescription>
        </DialogHeader>
        <form
          onSubmit={(event) => {
            event.preventDefault();
            if (valid) onDone(value.trim());
          }}
          className="flex flex-col gap-4"
        >
          <Input
            id={id}
            aria-label="执行目录的绝对路径"
            autoFocus
            placeholder="/path/to/project"
            className="font-mono"
            value={value}
            onChange={(event) => setValue(event.target.value)}
          />
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onDone(null)}
            >
              取消
            </Button>
            <Button type="submit" disabled={!valid}>
              使用这个目录
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
