import { Box } from 'lucide-react';
import { useId, type SVGProps } from 'react';

import { cn } from '@/utils/cn';

export interface BrandIconProps extends SVGProps<SVGSVGElement> {
  size?: number | string;
  monochrome?: boolean;
}

/**
 * 1. Claude Code 官方星芒矢量图标（零硬编码色值，通过 `--brand-claude` 渲染固有陶土橙）。
 */
export function ClaudeBrandIcon({
  size = 14,
  monochrome = false,
  className,
  ...props
}: BrandIconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      data-harness-icon="claude"
      className={cn('shrink-0', className)}
      {...props}
    >
      <path
        d="M4.709 15.955l4.72-2.647.08-.23-.08-.128H9.2l-.79-.048-2.698-.073-2.339-.097-2.266-.122-.571-.121L0 11.784l.055-.352.48-.321.686.06 1.52.103 2.278.158 1.652.097 2.449.255h.389l.055-.157-.134-.098-.103-.097-2.358-1.596-2.552-1.688-1.336-.972-.724-.491-.364-.462-.158-1.008.656-.722.881.06.225.061.893.686 1.908 1.476 2.491 1.833.365.304.145-.103.019-.073-.164-.274-1.355-2.446-1.446-2.49-.644-1.032-.17-.619a2.97 2.97 0 01-.104-.729L6.283.134 6.696 0l.996.134.42.364.62 1.414 1.002 2.229 1.555 3.03.456.898.243.832.091.255h.158V9.01l.128-1.706.237-2.095.23-2.695.08-.76.376-.91.747-.492.584.28.48.685-.067.444-.286 1.851-.559 2.903-.364 1.942h.212l.243-.242.985-1.306 1.652-2.064.73-.82.85-.904.547-.431h1.033l.76 1.129-.34 1.166-1.064 1.347-.881 1.142-1.264 1.7-.79 1.36.073.11.188-.02 2.856-.606 1.543-.28 1.841-.315.833.388.091.395-.328.807-1.969.486-2.309.462-3.439.813-.042.03.049.061 1.549.146.662.036h1.622l3.02.225.79.522.474.638-.079.485-1.215.62-1.64-.389-3.829-.91-1.312-.329h-.182v.11l1.093 1.068 2.006 1.81 2.509 2.33.127.578-.322.455-.34-.049-2.205-1.657-.851-.747-1.926-1.62h-.128v.17l.444.649 2.345 3.521.122 1.08-.17.353-.608.213-.668-.122-1.374-1.925-1.415-2.167-1.143-1.943-.14.08-.674 7.254-.316.37-.729.28-.607-.461-.322-.747.322-1.476.389-1.924.315-1.53.286-1.9.17-.632-.012-.042-.14.018-1.434 1.967-2.18 2.945-1.726 1.845-.414.164-.717-.37.067-.662.401-.589 2.388-3.036 1.44-1.882.93-1.086-.006-.158h-.055L4.132 18.56l-1.13.146-.487-.456.061-.746.231-.243 1.908-1.312-.006.006z"
        fill={monochrome ? 'currentColor' : 'var(--brand-claude)'}
        fillRule="nonzero"
      />
    </svg>
  );
}

/**
 * 2. Codex（OpenAI）官方花瓣结矢量图标（继承 `currentColor` 自动适配 Light / Dark 主题）。
 */
export function CodexBrandIcon({
  size = 14,
  className,
  ...props
}: BrandIconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="currentColor"
      fillRule="evenodd"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      data-harness-icon="codex"
      className={cn('shrink-0', className)}
      {...props}
    >
      <path d="M9.205 8.658v-2.26c0-.19.072-.333.238-.428l4.543-2.616c.619-.357 1.356-.523 2.117-.523 2.854 0 4.662 2.212 4.662 4.566 0 .167 0 .357-.024.547l-4.71-2.759a.797.797 0 00-.856 0l-5.97 3.473zm10.609 8.8V12.06c0-.333-.143-.57-.429-.737l-5.97-3.473 1.95-1.118a.433.433 0 01.476 0l4.543 2.617c1.309.76 2.189 2.378 2.189 3.948 0 1.808-1.07 3.473-2.76 4.163zM7.802 12.703l-1.95-1.142c-.167-.095-.239-.238-.239-.428V5.899c0-2.545 1.95-4.472 4.591-4.472 1 0 1.927.333 2.712.928L8.23 5.067c-.285.166-.428.404-.428.737v6.898zM12 15.128l-2.795-1.57v-3.33L12 8.658l2.795 1.57v3.33L12 15.128zm1.796 7.23c-1 0-1.927-.332-2.712-.927l4.686-2.712c.285-.166.428-.404.428-.737v-6.898l1.974 1.142c.167.095.238.238.238.428v5.233c0 2.545-1.974 4.472-4.614 4.472zm-5.637-5.303l-4.544-2.617c-1.308-.761-2.188-2.378-2.188-3.948A4.482 4.482 0 014.21 6.327v5.423c0 .333.143.571.428.738l5.947 3.449-1.95 1.118a.432.432 0 01-.476 0zm-.262 3.9c-2.688 0-4.662-2.021-4.662-4.519 0-.19.024-.38.047-.57l4.686 2.71c.286.167.571.167.856 0l5.97-3.448v2.26c0 .19-.07.333-.237.428l-4.543 2.616c-.619.357-1.356.523-2.117.523zm5.899 2.83a5.947 5.947 0 005.827-4.756C22.287 18.339 24 15.84 24 13.296c0-1.665-.713-3.282-1.998-4.448.119-.5.19-.999.19-1.498 0-3.401-2.759-5.947-5.946-5.947-.642 0-1.26.095-1.88.31A5.962 5.962 0 0010.205 0a5.947 5.947 0 00-5.827 4.757C1.713 5.447 0 7.945 0 10.49c0 1.666.713 3.283 1.998 4.448-.119.5-.19 1-.19 1.499 0 3.401 2.759 5.946 5.946 5.946.642 0 1.26-.095 1.88-.309a5.96 5.96 0 004.162 1.713z" />
    </svg>
  );
}

const ANTIGRAVITY_SILHOUETTE_PATH =
  'M33.0017 34.7292C34.7884 36.1587 37.4682 35.2056 35.0115 32.5854C27.6419 24.9626 29.2053 4 20.049 4C10.8927 4 12.456 24.9626 5.08629 32.5854C2.40641 35.4438 5.3096 36.1587 7.09621 34.7292C14.0192 29.7269 13.5726 20.913 20.049 20.913C26.5253 20.913 26.0787 29.7269 33.0017 34.7292Z';

/**
 * 3. Antigravity 官方多色柔光拱形矢量图标（`useId()` 隔离遮罩/滤镜 ID，防止同屏多实例冲突）。
 */
export function AntigravityBrandIcon({
  size = 14,
  monochrome = false,
  className,
  ...props
}: BrandIconProps) {
  const rawId = useId();
  const uid = rawId.replace(/[^a-zA-Z0-9_-]/g, '');

  if (monochrome) {
    return (
      <svg
        width={size}
        height={size}
        viewBox="3.5 3.5 33 33"
        fill="none"
        xmlns="http://www.w3.org/2000/svg"
        aria-hidden="true"
        data-harness-icon="agy"
        className={cn('shrink-0', className)}
        {...props}
      >
        <path d={ANTIGRAVITY_SILHOUETTE_PATH} fill="currentColor" />
      </svg>
    );
  }

  return (
    <svg
      width={size}
      height={size}
      viewBox="3.5 3.5 33 33"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      data-harness-icon="agy"
      className={cn('shrink-0', className)}
      {...props}
    >
      <mask
        id={`${uid}-m`}
        style={{ maskType: 'alpha' }}
        maskUnits="userSpaceOnUse"
        x="3"
        y="3"
        width="34"
        height="34"
      >
        <path d={ANTIGRAVITY_SILHOUETTE_PATH} fill="black" />
      </mask>
      <g mask={`url(#${uid}-m)`}>
        <g filter={`url(#${uid}-f0)`}>
          <path
            d="M2.6428 -3.09688C2.0994 2.00961 6.22486 6.70203 11.8573 7.38397C17.4897 8.06591 22.4962 4.47909 23.0395 -0.627401C23.5829 -5.73389 19.4575 -10.4263 13.8251 -11.1082C8.19268 -11.7902 3.1862 -8.20337 2.6428 -3.09688Z"
            fill="var(--brand-ag-yellow-1)"
          />
        </g>
        <g filter={`url(#${uid}-f1)`}>
          <path
            d="M24.359 13.5949C25.7702 20.0758 31.9478 24.0825 38.1572 22.5441C44.3666 21.0058 48.2563 14.5049 46.8451 8.0241C45.4339 1.54324 39.2563 -2.46345 33.0469 -0.925119C26.8375 0.613209 22.9479 7.11405 24.359 13.5949Z"
            fill="var(--brand-ag-red)"
          />
        </g>
        <g filter={`url(#${uid}-f2)`}>
          <path
            d="M-12.5892 17.9443C-10.8061 24.6327 -2.77556 28.0574 5.34752 25.5933C13.4706 23.1294 18.6101 15.7099 16.827 9.02145C15.0439 2.33301 7.0133 -1.09159 -1.10977 1.3724C-9.23284 3.83637 -14.3724 11.2559 -12.5892 17.9443Z"
            fill="var(--brand-ag-green)"
          />
        </g>
        <g filter={`url(#${uid}-f3)`}>
          <path
            d="M-6.1442 23.4854C-1.67415 28.3554 6.02429 28.048 11.0507 22.7989C16.0772 17.5497 16.5282 9.34639 12.0581 4.47628C7.58808 -0.39381 -0.110356 -0.0864739 -5.13679 5.16274C-10.1632 10.412 -10.6143 18.6153 -6.1442 23.4854Z"
            fill="var(--brand-ag-green)"
          />
        </g>
        <g filter={`url(#${uid}-f4)`}>
          <path
            d="M17.2432 41.8532C18.6312 48.2281 24.4218 52.24 30.1768 50.8142C35.9317 49.3883 39.4718 43.0649 38.0837 36.6901C36.6958 30.3153 30.9053 26.3034 25.1501 27.7291C19.3952 29.155 15.8551 35.4784 17.2432 41.8532Z"
            fill="var(--brand-ag-blue)"
          />
        </g>
        <g filter={`url(#${uid}-f5)`}>
          <path
            d="M7.43056 -9.06427C4.52402 -2.15801 7.70398 6.09157 14.5332 9.36164C21.3624 12.6317 29.2548 9.68399 32.1612 2.77772C35.0679 -4.12855 31.8879 -12.3781 25.0588 -15.6482C18.2295 -18.9183 10.3371 -15.9705 7.43056 -9.06427Z"
            fill="var(--brand-ag-amber)"
          />
        </g>
        <g filter={`url(#${uid}-f6)`}>
          <path
            d="M-0.355758 57.5976C-7.3922 54.6515 4.6329 30.4094 7.6231 22.2847C10.6134 14.1599 18.7416 9.96211 25.778 12.9086C32.8145 15.855 41.1549 32.0836 38.1644 40.2085C35.1742 48.3331 6.6807 60.544 -0.355758 57.5976Z"
            fill="var(--brand-ag-blue)"
          />
        </g>
        <g filter={`url(#${uid}-f7)`}>
          <path
            d="M42.2801 27.4246C40.3961 29.7697 35.48 28.5738 31.2997 24.7533C27.1193 20.9328 25.2575 15.9345 27.1413 13.5892C29.0251 11.244 33.9411 12.4399 38.1215 16.2604C42.3019 20.0809 44.1638 25.0792 42.2801 27.4246Z"
            fill="var(--brand-ag-blue-light)"
          />
        </g>
        <g filter={`url(#${uid}-f8)`}>
          <path
            d="M28.2171 15.4855C35.9652 21.076 44.8873 21.4433 48.1454 16.3058C51.4034 11.1683 47.7636 2.47155 40.0155 -3.11898C32.2675 -8.7095 23.3454 -9.07676 20.0874 -3.93929C16.8293 1.19821 20.4691 9.89496 28.2171 15.4855Z"
            fill="var(--brand-ag-red)"
          />
        </g>
        <g filter={`url(#${uid}-f9)`}>
          <path
            d="M2.78038 6.39313C0.860867 11.3323 1.48778 16.3015 4.18063 17.4922C6.87347 18.6829 10.6125 15.6442 12.5321 10.7051C14.4516 5.76593 13.8246 0.796692 11.1318 -0.394021C8.43895 -1.58473 4.69989 1.45397 2.78038 6.39313Z"
            fill="var(--brand-ag-yellow-2)"
          />
        </g>
      </g>
      <defs>
        <filter
          id={`${uid}-f0`}
          x="0.024"
          y="-13.762"
          width="25.634"
          height="23.799"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="1.285" />
        </filter>
        <filter
          id={`${uid}-f1`}
          x="11.643"
          y="-13.681"
          width="47.919"
          height="48.981"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="6.214" />
        </filter>
        <filter
          id={`${uid}-f2`}
          x="-23.507"
          y="-9.991"
          width="51.252"
          height="46.948"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="5.282" />
        </filter>
        <filter
          id={`${uid}-f3`}
          x="-19.787"
          y="-9.549"
          width="45.488"
          height="47.059"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="5.282" />
        </filter>
        <filter
          id={`${uid}-f4`}
          x="6.903"
          y="17.402"
          width="41.521"
          height="43.738"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="5.02" />
        </filter>
        <filter
          id={`${uid}-f5`}
          x="-2.745"
          y="-26.081"
          width="45.081"
          height="45.875"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="4.549" />
        </filter>
        <filter
          id={`${uid}-f6`}
          x="-10.656"
          y="3.842"
          width="57.571"
          height="62.33"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="4.063" />
        </filter>
        <filter
          id={`${uid}-f7`}
          x="19.136"
          y="5.118"
          width="31.15"
          height="30.778"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="3.635" />
        </filter>
        <filter
          id={`${uid}-f8`}
          x="12.753"
          y="-13.705"
          width="42.727"
          height="39.777"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="3.07" />
        </filter>
        <filter
          id={`${uid}-f9`}
          x="-5.932"
          y="-8.253"
          width="27.177"
          height="33.604"
          filterUnits="userSpaceOnUse"
          colorInterpolationFilters="sRGB"
        >
          <feGaussianBlur stdDeviation="3.8" />
        </filter>
      </defs>
    </svg>
  );
}

/**
 * 统一 Harness 图标分发入口（供 EnginesSection、AgentsSection、BotAgentPicker、NewBotDialog、SessionHandoverDialog 复用）。
 */
export function HarnessIcon({
  engine,
  size = 14,
  monochrome = false,
  className,
}: {
  engine: string;
  size?: number;
  monochrome?: boolean;
  className?: string;
}) {
  switch (engine) {
    case 'claude':
      return (
        <ClaudeBrandIcon
          size={size}
          monochrome={monochrome}
          className={className}
        />
      );
    case 'codex':
      return <CodexBrandIcon size={size} className={className} />;
    case 'agy':
    case 'antigravity':
      return (
        <AntigravityBrandIcon
          size={size}
          monochrome={monochrome}
          className={className}
        />
      );
    default:
      return (
        <Box
          aria-hidden="true"
          data-harness-icon={engine || 'native'}
          style={{ width: size, height: size }}
          className={cn('shrink-0', className)}
        />
      );
  }
}
