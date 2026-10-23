import { Static, Text, useCursor, useStdin, useStdout } from 'ink';
import { useEffect, useSyncExternalStore } from 'react';

import type { Controller } from './controller';

import type { Printed } from '@/features/transcript';
import { parseInputs } from '@/lib/input/keys';

/** 已提交的条目经 Static 写进 scrollback；动态帧（live 区与 dock）是控制器算好的行。 */
export function App({ controller }: { controller: Controller }) {
  const snapshot = useSyncExternalStore(
    controller.subscribe,
    controller.getSnapshot,
  );
  const { stdout } = useStdout();
  const { internal_eventEmitter: input, setRawMode } = useStdin();
  const { setCursorPosition } = useCursor();

  useEffect(() => {
    setRawMode(true);
    const handle = (data: string) => {
      for (const event of parseInputs(data)) controller.onKey(event);
    };
    input.on('input', handle);
    return () => {
      input.removeListener('input', handle);
      setRawMode(false);
    };
  }, [controller, input, setRawMode]);

  useEffect(() => {
    const resize = () => controller.resize(stdout.columns, stdout.rows);
    stdout.on('resize', resize);
    return () => {
      stdout.removeListener('resize', resize);
    };
  }, [controller, stdout]);

  useEffect(() => {
    setCursorPosition(snapshot.frame.cursor ?? undefined);
  });

  return (
    <>
      <Static key={snapshot.epoch} items={snapshot.printed as Printed[]}>
        {(item) => <Text key={item.key}>{item.lines.join('\n')}</Text>}
      </Static>
      <Text wrap="truncate">{snapshot.frame.lines.join('\n')}</Text>
    </>
  );
}
