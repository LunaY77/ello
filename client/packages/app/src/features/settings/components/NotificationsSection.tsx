import {
  DENIED_HOW,
  KIND_TEXT,
  NOT_READABLE,
} from '../model/notification-text';

import { Page, WhereToChange } from './SettingsParts';

import { Button } from '@/components/ui/button';
import { Label } from '@/components/ui/label';
import { useNotificationPermission } from '@/features/notifications';
import { isDesktop } from '@/lib/platform';
import { NOTIFICATION_KINDS, usePrefsStore } from '@/store/prefs';

/** 设置里的“通知”：系统是否允许、总开关和四类各一个开关；开关存在本机。 */
export function NotificationsSection() {
  const prefs = usePrefsStore((state) => state.notifications);
  const set = usePrefsStore((state) => state.setNotification);
  const { permission, ask } = useNotificationPermission();
  return (
    <Page
      title="通知"
      intro="窗口不在前台时，Ello 用系统通知叫你；点通知回到对应的会话或页面。窗口在前台时不通知。"
    >
      <PermissionState permission={permission} onAsk={() => void ask()} />
      <section className="flex flex-col gap-3" aria-label="通知开关">
        <Switch
          id="notify-enabled"
          label="允许通知"
          hint="关掉后下面四类都不通知。"
          checked={prefs.enabled}
          onChange={(value) => {
            set('enabled', value);
          }}
        />
        <div className="flex flex-col gap-3 border-l border-border pl-4">
          {NOTIFICATION_KINDS.map((kind) => (
            <Switch
              key={kind}
              id={`notify-${kind}`}
              label={KIND_TEXT[kind].label}
              hint={KIND_TEXT[kind].hint}
              checked={prefs[kind]}
              disabled={!prefs.enabled}
              onChange={(value) => {
                set(kind, value);
              }}
            />
          ))}
        </div>
      </section>
      <p className="text-xs text-muted-foreground">
        开关记在这台设备的本地设置里，不会同步到别处。
      </p>
      <WhereToChange>
        开关改了立刻生效。系统是否允许通知由
        {isDesktop() ? '系统设置' : '浏览器'}
        决定，App 改不了。
      </WhereToChange>
    </Page>
  );
}

function PermissionState({
  permission,
  onAsk,
}: {
  permission: ReturnType<typeof useNotificationPermission>['permission'];
  onAsk: () => void;
}) {
  if (permission === null) return null;
  if (permission === 'granted')
    return (
      <p className="text-muted-foreground" role="status">
        系统允许通知。
      </p>
    );
  if (permission === 'unknown')
    return (
      <p className="text-muted-foreground" role="status">
        无法确认系统是否允许通知，请到系统设置里查看。{NOT_READABLE}
      </p>
    );
  if (permission === 'unsupported')
    return (
      <p className="text-destructive" role="status">
        这个浏览器不支持系统通知。
      </p>
    );
  if (permission === 'default')
    return (
      <div className="flex flex-col items-start gap-2" role="status">
        <p className="text-muted-foreground">
          还没有向系统申请通知的权限。第一次要发通知时会申请，也可以现在申请。
        </p>
        <Button variant="outline" size="sm" onClick={onAsk}>
          申请通知权限
        </Button>
      </div>
    );
  return (
    <div
      className="flex flex-col gap-1 rounded-lg border border-destructive/40 px-3 py-2"
      role="alert"
    >
      <p className="font-medium text-destructive">系统没有允许通知</p>
      <p className="text-muted-foreground">
        {isDesktop() ? DENIED_HOW.desktop : DENIED_HOW.browser}
      </p>
    </div>
  );
}

function Switch({
  id,
  label,
  hint,
  checked,
  disabled,
  onChange,
}: {
  id: string;
  label: string;
  hint: string;
  checked: boolean;
  disabled?: boolean;
  onChange: (value: boolean) => void;
}) {
  return (
    <div className="flex items-start gap-2">
      <input
        id={id}
        type="checkbox"
        className="mt-0.5 size-4 accent-primary"
        checked={checked}
        disabled={disabled}
        onChange={(event) => {
          onChange(event.target.checked);
        }}
      />
      <div className="flex flex-col">
        <Label htmlFor={id} className="font-normal">
          {label}
        </Label>
        <span className="text-xs text-muted-foreground">{hint}</span>
      </div>
    </div>
  );
}
