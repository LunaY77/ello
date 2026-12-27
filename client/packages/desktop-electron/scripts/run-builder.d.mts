export type BuilderTargetPlatform = 'darwin' | 'win32' | 'linux';

export interface BuilderSigningPlan {
  targetPlatform: BuilderTargetPlatform;
  signed: boolean;
  notarize: boolean;
  childEnv: Record<string, string | undefined>;
  extraBuilderArgs: string[];
}

export interface MaterializedAppleApiKey {
  filePath: string;
  materialized: boolean;
  cleanup: () => void;
}

export function resolveBuilderTargetPlatform(
  userArgs: readonly string[],
  hostPlatform?: NodeJS.Platform,
): BuilderTargetPlatform;

export function materializeAppleApiKeyFile(
  rawValue: string | undefined,
  options?: { tempRoot?: string },
): MaterializedAppleApiKey;

export function resolveBuilderSigningPlan(params: {
  userArgs: readonly string[];
  env: Record<string, string | undefined>;
  hostPlatform?: NodeJS.Platform;
}): BuilderSigningPlan;
