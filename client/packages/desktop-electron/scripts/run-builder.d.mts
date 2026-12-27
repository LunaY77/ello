export type BuilderTargetPlatform = 'darwin' | 'win32' | 'linux';

export interface BuilderSigningPlan {
  targetPlatform: BuilderTargetPlatform;
  signed: boolean;
  notarize: boolean;
  childEnv: Record<string, string | undefined>;
  extraBuilderArgs: string[];
}

export function resolveBuilderTargetPlatform(
  userArgs: readonly string[],
  hostPlatform?: NodeJS.Platform,
): BuilderTargetPlatform;

export function resolveBuilderSigningPlan(params: {
  userArgs: readonly string[];
  env: Record<string, string | undefined>;
  hostPlatform?: NodeJS.Platform;
}): BuilderSigningPlan;
