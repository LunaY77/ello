import { buildGoServerBinary } from './go-server-launcher';

/**
 * Playwright global setup: compiles `server/cmd/ello-server` once before any
 * workers start and shares the prebuilt path via `ELLO_GO_SERVER_BIN`.
 */
export default function globalSetup(): void {
  const binaryPath = buildGoServerBinary();
  process.env.ELLO_GO_SERVER_BIN = binaryPath;
}
