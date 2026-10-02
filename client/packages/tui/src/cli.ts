import { runDaemonCommand } from '@ello/client/node';
import { isPrint } from './print/args.js';
import { runPrint } from './print/run.js';

async function main(argv: readonly string[]): Promise<number> {
  if (argv[0] === 'daemon') return await runDaemonCommand(argv.slice(1), { stdout: process.stdout, stderr: process.stderr });
  if (isPrint(argv)) {
    return await runPrint(argv, {
      stdout: process.stdout,
      stderr: process.stderr,
      stdin: process.stdin,
      env: process.env,
      cwd: process.cwd(),
      onSignal(handler) {
        process.on('SIGINT', handler);
        process.on('SIGTERM', handler);
        return () => {
          process.removeListener('SIGINT', handler);
          process.removeListener('SIGTERM', handler);
        };
      },
    });
  }
  const { runTui } = await import('./tui.js');
  return await runTui(argv);
}

process.exitCode = await main(process.argv.slice(2));
