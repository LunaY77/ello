/** listbox 中第 index 个 option 的 DOM id（aria-activedescendant）。 */
export function optionId(listId: string, index: number): string {
  return `${listId}-option-${index}`;
}
