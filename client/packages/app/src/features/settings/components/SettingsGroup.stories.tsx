import type { Meta, StoryObj } from '@storybook/react-vite';

import {
  SettingsGroup,
  SettingsRow,
  SettingsSearchProvider,
} from './SettingsParts';

import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select';
import { Switch } from '@/components/ui/switch';

function SettingsGroupDemo({
  query = '',
  worstCase = false,
}: {
  query?: string;
  worstCase?: boolean;
}) {
  return (
    <SettingsSearchProvider query={query} sectionMatched={false}>
      <div className="mx-auto flex w-full max-w-[720px] flex-col gap-5 p-6">
        <SettingsGroup title="常规偏好">
          <SettingsRow
            title={
              worstCase
                ? '超长设置项标题用于验证在窄屏或长文案情况下不会把右侧控件挤出卡片边界导致横向溢出'
                : '默认权限模式'
            }
            control={
              <Select defaultValue="accept_edits">
                <SelectTrigger
                  size="sm"
                  aria-label="默认权限模式"
                  className="min-w-[144px]"
                >
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="ask">每次询问</SelectItem>
                  <SelectItem value="accept_edits">自动接受编辑</SelectItem>
                  <SelectItem value="smart_auto">智能自动</SelectItem>
                </SelectContent>
              </Select>
            }
          />
          <SettingsRow
            title="窗口在前台时不弹系统通知"
            control={
              <Switch defaultChecked aria-label="窗口在前台时不弹系统通知" />
            }
          />
        </SettingsGroup>

        <SettingsGroup title="空组自动隐藏测试组">
          <SettingsRow
            title="仅匹配特定关键词的行"
            searchText="only-special-token"
            control={<Switch aria-label="仅匹配特定关键词的行" />}
          />
        </SettingsGroup>
      </div>
    </SettingsSearchProvider>
  );
}

const meta = {
  title: 'Settings/SettingsGroup',
  component: SettingsGroupDemo,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof SettingsGroupDemo>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {
  args: { query: '', worstCase: false },
};

export const WorstCaseAndEmptyGroupHidden: Story = {
  args: { query: '权限', worstCase: true },
};
