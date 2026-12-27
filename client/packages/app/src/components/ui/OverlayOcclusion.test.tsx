// @vitest-environment jsdom
import { render, screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { StrictMode, useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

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

    // Uncontrolled Dialog + concurrent Popover stacking
    const stacked = render(
      <div>
        <Dialog>
          <DialogTrigger asChild>
            <button type="button">Open dialog</button>
          </DialogTrigger>
          <DialogContent>
            <DialogTitle>Uncontrolled dialog</DialogTitle>
            <DialogDescription>Nested overlay check</DialogDescription>
            <Popover defaultOpen>
              <PopoverTrigger asChild>
                <button type="button">Inner popover</button>
              </PopoverTrigger>
              <PopoverContent>Inner content</PopoverContent>
            </Popover>
          </DialogContent>
        </Dialog>
      </div>,
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(screen.getByRole('button', { name: 'Open dialog' }));
    // Both Dialog (+1) and its mounted defaultOpen Popover (+1) hold references
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(2);

    stacked.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });
});
