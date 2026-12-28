// @vitest-environment jsdom
import { fireEvent, render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { StrictMode, useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuTrigger,
} from './context-menu';
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogTitle,
  DialogTrigger,
} from './dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from './dropdown-menu';
import { Popover, PopoverContent, PopoverTrigger } from './popover';
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from './select';

import { getOverlaysState, resetOverlaysState } from '@/store/overlays';

describe('Radix overlay primitives built-in nativeBrowserOcclusion', () => {
  beforeEach(() => {
    resetOverlaysState();
  });

  it('tracks controlled and uncontrolled Popover open/close/unmount under StrictMode without leaks', async () => {
    const user = userEvent.setup();
    const onOpenChange = vi.fn();

    const uncontrolled = render(
      <StrictMode>
        <Popover defaultOpen={false} onOpenChange={onOpenChange}>
          <PopoverTrigger asChild>
            <button type="button">Toggle popover</button>
          </PopoverTrigger>
          <PopoverContent>Popover body</PopoverContent>
        </Popover>
      </StrictMode>,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByRole('button', { name: 'Toggle popover' }));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    expect(onOpenChange).toHaveBeenCalledWith(true);

    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(onOpenChange).toHaveBeenCalledWith(false);

    // Re-open uncontrolled Popover and unmount directly -> count must reset to 0
    await user.click(screen.getByRole('button', { name: 'Toggle popover' }));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    uncontrolled.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Controlled Popover
    const controlled = render(
      <Popover open>
        <PopoverTrigger asChild>
          <button type="button">Controlled trigger</button>
        </PopoverTrigger>
        <PopoverContent>Controlled body</PopoverContent>
      </Popover>,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    controlled.rerender(
      <Popover open={false}>
        <PopoverTrigger asChild>
          <button type="button">Controlled trigger</button>
        </PopoverTrigger>
        <PopoverContent>Controlled body</PopoverContent>
      </Popover>,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    controlled.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('tracks controlled and uncontrolled DropdownMenu across item selection, Escape, and unmount', async () => {
    const user = userEvent.setup();
    const onSelect = vi.fn();

    const view = render(
      <StrictMode>
        <DropdownMenu defaultOpen>
          <DropdownMenuTrigger asChild>
            <button type="button">Menu trigger</button>
          </DropdownMenuTrigger>
          <DropdownMenuContent>
            <DropdownMenuItem onSelect={onSelect}>Run check</DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </StrictMode>,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByRole('menuitem', { name: 'Run check' }));
    expect(onSelect).toHaveBeenCalledTimes(1);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.click(screen.getByRole('button', { name: 'Menu trigger' }));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    view.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('tracks controlled and uncontrolled Dialog, preserves occlusion when controlled close is vetoed, and stacks multiple overlays cleanly', async () => {
    const user = userEvent.setup();

    function ControlledVetoHost() {
      const [open, setOpen] = useState(true);
      const [locked, setLocked] = useState(true);
      return (
        <Dialog
          open={open}
          onOpenChange={(next) => {
            if (!locked) {
              setOpen(next);
            }
          }}
        >
          <DialogContent>
            <DialogTitle>Confirm action</DialogTitle>
            <DialogDescription>Dialog body</DialogDescription>
            <button
              type="button"
              onClick={() => {
                setLocked(false);
              }}
            >
              Unlock close
            </button>
            <DialogClose asChild>
              <button type="button">Dismiss dialog</button>
            </DialogClose>
          </DialogContent>
        </Dialog>
      );
    }

    const controlled = render(<ControlledVetoHost />);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // Vetoed close while locked must NOT decrement occlusion prematurely
    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByRole('button', { name: 'Unlock close' }));
    await user.click(screen.getByRole('button', { name: 'Dismiss dialog' }));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    controlled.unmount();

    // Uncontrolled Dialog + concurrent inner Popover full state transition (0 -> 1 -> 2 -> 1 -> 0)
    const stacked = render(
      <div>
        <Dialog>
          <DialogTrigger asChild>
            <button type="button">Open dialog</button>
          </DialogTrigger>
          <DialogContent>
            <DialogTitle>Uncontrolled dialog</DialogTitle>
            <DialogDescription>Nested overlay check</DialogDescription>
            <Popover>
              <PopoverTrigger asChild>
                <button type="button">Inner popover</button>
              </PopoverTrigger>
              <PopoverContent>Inner content</PopoverContent>
            </Popover>
            <DialogClose asChild>
              <button type="button">Close outer dialog</button>
            </DialogClose>
          </DialogContent>
        </Dialog>
      </div>,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(screen.getByRole('button', { name: 'Open dialog' }));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // Opening inner Popover increments occlusion count to 2
    await user.click(screen.getByRole('button', { name: 'Inner popover' }));
    expect(screen.getByText('Inner content')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(2);

    // Closing ONLY inner Popover decrements count back to 1 while outer Dialog keeps occlusion active
    await user.keyboard('{Escape}');
    expect(screen.queryByText('Inner content')).not.toBeInTheDocument();
    expect(screen.getByText('Uncontrolled dialog')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // Closing outer Dialog returns count cleanly to 0
    await user.click(
      screen.getByRole('button', { name: 'Close outer dialog' }),
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Re-open both and verify unmount cleanly resets stacked count from 2 -> 0
    await user.click(screen.getByRole('button', { name: 'Open dialog' }));
    await user.click(screen.getByRole('button', { name: 'Inner popover' }));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(2);
    stacked.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('honors occludeNativeBrowser={false} opt-out on Popover without incrementing nativeBrowserOccludedCount', async () => {
    const user = userEvent.setup();

    const view = render(
      <Popover occludeNativeBrowser={false}>
        <PopoverTrigger asChild>
          <button type="button">Open allow-browser popover</button>
        </PopoverTrigger>
        <PopoverContent data-ello-allow-native-browser="true">
          Side annotation list
        </PopoverContent>
      </Popover>,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(
      screen.getByRole('button', { name: 'Open allow-browser popover' }),
    );
    expect(screen.getByText('Side annotation list')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // Dynamic toggle from occludeNativeBrowser={true} -> false releases occlusion immediately
    view.rerender(
      <Popover open occludeNativeBrowser>
        <PopoverTrigger asChild>
          <button type="button">Open allow-browser popover</button>
        </PopoverTrigger>
        <PopoverContent>Regular popover</PopoverContent>
      </Popover>,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    view.rerender(
      <Popover open occludeNativeBrowser={false}>
        <PopoverTrigger asChild>
          <button type="button">Open allow-browser popover</button>
        </PopoverTrigger>
        <PopoverContent>Opt-out popover</PopoverContent>
      </Popover>,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    view.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('tracks Select and ContextMenu occlusion symmetrically on open, close, opt-out, and unmount', async () => {
    const user = userEvent.setup();

    const selectView = render(
      <StrictMode>
        <Select defaultValue="a" defaultOpen>
          <SelectTrigger aria-label="Choose option">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value="a">Option A</SelectItem>
            <SelectItem value="b">Option B</SelectItem>
          </SelectContent>
        </Select>
      </StrictMode>,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    selectView.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    const optOutSelect = render(
      <Select open occludeNativeBrowser={false} defaultValue="a">
        <SelectTrigger aria-label="Opt-out select">
          <SelectValue />
        </SelectTrigger>
        <SelectContent>
          <SelectItem value="a">Option A</SelectItem>
        </SelectContent>
      </Select>,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    optOutSelect.unmount();

    const ctxView = render(
      <StrictMode>
        <ContextMenu>
          <ContextMenuTrigger asChild>
            <div data-testid="ctx-target">Right-click target</div>
          </ContextMenuTrigger>
          <ContextMenuContent>
            <ContextMenuItem>Copy</ContextMenuItem>
          </ContextMenuContent>
        </ContextMenu>
      </StrictMode>,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    fireEvent.contextMenu(screen.getByTestId('ctx-target'));
    expect(await screen.findByRole('menuitem', { name: 'Copy' })).toBeVisible();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    fireEvent.contextMenu(screen.getByTestId('ctx-target'));
    expect(await screen.findByRole('menuitem', { name: 'Copy' })).toBeVisible();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    ctxView.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });
});
