/** Core derives this role from live root identity; it is never a business role. */
export const isCoreManagedRootRole = (
  role: { code?: string; scope?: string } | null | undefined,
): boolean => role?.scope === "system" && role.code === "root";

export function directMemberCountLabel(
  role: { scope?: string; member_count?: number | null },
  t: (key: string, params: Record<string, number>) => string,
) {
  if (role.scope === "system") return t("organization.permission.notApplicable", {});
  const count = role.member_count;
  return typeof count === "number" && Number.isSafeInteger(count) && count >= 0
    ? t("organization.permission.directMemberCount", { count })
    : "—";
}
