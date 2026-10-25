import { useId, useState } from 'react';

import { useConnectionEnv } from '../hooks/use-connections';

import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { connectFailureText } from '@/lib/errors';
import { useConnectionView } from '@/store/connections';

/** Web 版没有可用 token 时：字标、token 输入框、“在此设备上记住”与“连接”。 */
export function LoginForm() {
  const { login } = useConnectionEnv();
  const [token, setToken] = useState('');
  const [remember, setRemember] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const failure = useConnectionView('origin', (state) =>
    state?.connection.status === 'unavailable'
      ? state.connection.failure
      : null,
  );
  const connecting = useConnectionView(
    'origin',
    (state) => state?.connection.status === 'connecting',
  );
  const id = useId();
  return (
    <main className="flex min-h-dvh items-center justify-center bg-sidebar p-4">
      <form
        aria-labelledby={`${id}-title`}
        className="flex w-[calc(360rem/14)] flex-col gap-4 rounded-xl border border-border bg-card p-6 shadow-lg"
        onSubmit={(event) => {
          event.preventDefault();
          if (!token.trim()) return;
          setSubmitted(true);
          login?.(token.trim(), remember);
        }}
      >
        <h1 id={`${id}-title`} className="text-xl font-semibold tracking-tight">
          Ello
        </h1>
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-token`}>访问 token</Label>
          <Input
            id={`${id}-token`}
            type="password"
            autoComplete="current-password"
            autoFocus
            value={token}
            onChange={(event) => setToken(event.target.value)}
            aria-invalid={submitted && failure ? true : undefined}
            aria-describedby={submitted && failure ? `${id}-error` : undefined}
          />
          {submitted && failure && (
            <p
              id={`${id}-error`}
              role="alert"
              className="text-xs text-destructive"
            >
              {connectFailureText(failure).text}
            </p>
          )}
        </div>
        <label className="flex items-center gap-2 text-sm">
          <Checkbox
            checked={remember}
            onCheckedChange={(value) => setRemember(value === true)}
          />
          在此设备上记住
        </label>
        <Button
          type="submit"
          className="w-full"
          disabled={!token.trim() || connecting}
        >
          连接
        </Button>
      </form>
    </main>
  );
}
