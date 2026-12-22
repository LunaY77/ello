import { SessionComposer, type SessionComposerProps } from './SessionComposer';

export {
  SessionComposer,
  type SessionComposerProps,
  type SessionComposerSubmitMeta,
} from './SessionComposer';

export type ComposerProps = SessionComposerProps;

/** 单聊默认输入器导出（透传至 `<SessionComposer />`）。 */
export function Composer(props: ComposerProps) {
  return <SessionComposer {...props} />;
}
