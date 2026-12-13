import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { MoreHorizontal, Pencil, Plus, ShieldCheck, Trash2, UserPlus, Users } from "lucide-react";
import { toast } from "sonner";
import { api, errorMessage, seg } from "@/lib/api";
import { useMe } from "@/lib/auth";
import type { Account } from "@/lib/types";
import { timeAgo } from "@/lib/utils";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardBody, CardHeader } from "@/components/ui/card";
import { Confirm, Dialog, DialogContent } from "@/components/ui/dialog";
import { Field, Input } from "@/components/ui/input";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { Empty, Skeleton, Table } from "@/components/ui/misc";
import { Select } from "@/components/ui/select";
import { FeaturesChoiceField, type FeaturesChoice } from "@/components/features-choice";

type Role = { name: string; description: string; capabilities: string[]; builtin: boolean };
type Capability = { name: string; description: string };

const ROLE_BLURB: Record<string, string> = {
  owner: "Full control, including accounts.",
  operator: "Runs the node day to day.",
  viewer: "Can look, not change.",
};

function useRoles() {
  return useQuery({ queryKey: ["accounts", "roles"], queryFn: async () => (await api.get<{ roles: Role[] }>("/roles")).roles });
}

export function AccountsPanel() {
  const { me } = useMe();
  const qc = useQueryClient();
  const accounts = useQuery({ queryKey: ["accounts"], queryFn: async () => (await api.get<{ accounts: Account[] }>("/accounts")).accounts });
  const roles = useRoles();
  const [dlg, setDlg] = useState<{ kind: "create" } | { kind: "role" | "password" | "delete"; acc: Account } | null>(null);

  const patch = useMutation({
    mutationFn: ({ id, body }: { id: string; body: { role?: string; disabled?: boolean } }) => api.patch(`/accounts/${seg(id)}`, body),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["accounts"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  const del = useMutation({
    mutationFn: (id: string) => api.del(`/accounts/${seg(id)}`),
    onSuccess: () => {
      toast.success("Account deleted");
      qc.invalidateQueries({ queryKey: ["accounts"] });
    },
    onError: (e) => toast.error(errorMessage(e)),
  });

  const list = accounts.data ?? [];
  return (
    <div className="space-y-6">
      <section className="space-y-3">
        <div className="flex flex-wrap items-center gap-3">
          <p className="min-w-0 basis-full text-[13px] text-muted sm:basis-0 sm:flex-1">People who can sign in to this node. Each has a role that decides what they can do.</p>
          <Button variant="primary" onClick={() => setDlg({ kind: "create" })}>
            <UserPlus /> Add person
          </Button>
        </div>
        <Card>
          {accounts.isLoading ? (
            <div className="space-y-2 p-4">
              <Skeleton className="h-10" />
              <Skeleton className="h-10" />
            </div>
          ) : accounts.error ? (
            <Empty title="Couldn't load accounts">{errorMessage(accounts.error)}</Empty>
          ) : list.length === 0 ? (
            <Empty icon={<Users />} title="No accounts" />
          ) : (
            <Table>
              <thead>
                <tr>
                  <th>Person</th>
                  <th>Role</th>
                  <th className="hidden sm:table-cell">Last signed in</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {list.map((a) => {
                  const self = a.id === me.account?.id;
                  return (
                    <tr key={a.id}>
                      <td>
                        <span className="font-medium">{a.username}</span>
                        {self ? <Badge className="ml-2">You</Badge> : null}
                        {a.disabled ? (
                          <Badge tone="warn" className="ml-2">
                            Disabled
                          </Badge>
                        ) : null}
                      </td>
                      <td>{a.role}</td>
                      <td className="hidden whitespace-nowrap text-muted sm:table-cell">{timeAgo(a.last_login_at)}</td>
                      <td className="text-right">
                        <Menu>
                          <MenuTrigger asChild>
                            <Button size="icon-sm" variant="ghost" aria-label={`Actions for ${a.username}`}>
                              <MoreHorizontal />
                            </Button>
                          </MenuTrigger>
                          <MenuContent>
                            <MenuItem icon={<ShieldCheck />} onSelect={() => setDlg({ kind: "role", acc: a })}>
                              Change role
                            </MenuItem>
                            <MenuItem icon={<Pencil />} onSelect={() => setDlg({ kind: "password", acc: a })}>
                              Reset password
                            </MenuItem>
                            <MenuItem disabled={self} onSelect={() => patch.mutate({ id: a.id, body: { disabled: !a.disabled } })}>
                              {a.disabled ? "Enable account" : "Disable account"}
                            </MenuItem>
                            <MenuSeparator />
                            <MenuItem danger disabled={self} icon={<Trash2 />} onSelect={() => setDlg({ kind: "delete", acc: a })}>
                              Delete account
                            </MenuItem>
                          </MenuContent>
                        </Menu>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </Table>
          )}
        </Card>
      </section>
      <RolesSection roles={roles.data ?? []} loading={roles.isLoading} />
      <Dialog open={!!dlg} onOpenChange={(o) => !o && setDlg(null)}>
        {dlg?.kind === "create" ? <CreateAccount roles={roles.data ?? []} onDone={() => setDlg(null)} /> : null}
        {dlg?.kind === "role" ? <ChangeRole acc={dlg.acc} roles={roles.data ?? []} onDone={() => setDlg(null)} /> : null}
        {dlg?.kind === "password" ? <ResetPassword acc={dlg.acc} onDone={() => setDlg(null)} /> : null}
        {dlg?.kind === "delete" ? (
          <DeleteAccount
            acc={dlg.acc}
            onDelete={() => del.mutateAsync(dlg.acc.id)}
            onDone={() => setDlg(null)}
          />
        ) : null}
      </Dialog>
    </div>
  );
}

function DeleteAccount({ acc, onDelete, onDone }: { acc: Account; onDelete: () => Promise<unknown>; onDone: () => void }) {
  const [busy, setBusy] = useState(false);
  return (
    <DialogContent
      title={`Delete ${acc.username}?`}
      description="Their account, sessions and API keys are removed for good."
      footer={
        <>
          <Button variant="ghost" onClick={onDone}>
            Cancel
          </Button>
          <Button
            variant="danger"
            loading={busy}
            onClick={async () => {
              setBusy(true);
              try {
                await onDelete();
                onDone();
              } catch {
                /* the mutation already toasted the error */
              } finally {
                setBusy(false);
              }
            }}
          >
            Delete
          </Button>
        </>
      }
    />
  );
}

const roleOptions = (roles: Role[]) => roles.map((r) => ({ value: r.name, label: r.name, hint: r.description || ROLE_BLURB[r.name] }));

function CreateAccount({ roles, onDone }: { roles: Role[]; onDone: () => void }) {
  const qc = useQueryClient();
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState("viewer");
  const [choice, setChoice] = useState<FeaturesChoice>("basic");
  const m = useMutation({
    mutationFn: () => api.post("/accounts", { username: username.trim(), password, role, features: choice }),
    onSuccess: () => {
      toast.success(`Added ${username}`);
      qc.invalidateQueries({ queryKey: ["accounts"] });
      onDone();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <DialogContent
      title="Add a person"
      description="They can sign in with this name and password. Ask them to change the password after their first sign-in."
      footer={
        <>
          <Button variant="ghost" onClick={onDone}>
            Cancel
          </Button>
          <Button variant="primary" loading={m.isPending} disabled={!username.trim() || !password} onClick={() => m.mutate()}>
            Add person
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <Field label="Username" htmlFor="a-user" help="Lower-case letters and numbers work best.">
          <Input id="a-user" autoFocus value={username} onChange={(e) => setUsername(e.target.value)} autoComplete="off" />
        </Field>
        <Field label="Password" htmlFor="a-pass" help="At least 10 characters; a short phrase of random words is good.">
          <Input id="a-pass" type="password" value={password} onChange={(e) => setPassword(e.target.value)} autoComplete="new-password" />
        </Field>
        <Field label="Role" htmlFor="a-role" help="What they're allowed to do. See the roles below.">
          <Select id="a-role" aria-label="Role" value={role} onChange={setRole} options={roleOptions(roles)} />
        </Field>
        <FeaturesChoiceField value={choice} onChange={setChoice} />
      </div>
    </DialogContent>
  );
}

function ChangeRole({ acc, roles, onDone }: { acc: Account; roles: Role[]; onDone: () => void }) {
  const qc = useQueryClient();
  const [role, setRole] = useState(acc.role);
  const m = useMutation({
    mutationFn: () => api.patch(`/accounts/${seg(acc.id)}`, { role }),
    onSuccess: () => {
      toast.success("Role changed");
      qc.invalidateQueries({ queryKey: ["accounts"] });
      onDone();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <DialogContent
      title={`Change role for ${acc.username}`}
      description="Their permissions change the next time they use llbox."
      footer={
        <>
          <Button variant="ghost" onClick={onDone}>
            Cancel
          </Button>
          <Button variant="primary" loading={m.isPending} disabled={role === acc.role} onClick={() => m.mutate()}>
            Save
          </Button>
        </>
      }
    >
      <Field label="Role" htmlFor="cr-role">
        <Select id="cr-role" aria-label="Role" value={role} onChange={setRole} options={roleOptions(roles)} />
      </Field>
    </DialogContent>
  );
}

function ResetPassword({ acc, onDone }: { acc: Account; onDone: () => void }) {
  const [pw, setPw] = useState("");
  const m = useMutation({
    mutationFn: () => api.post(`/accounts/${seg(acc.id)}/password`, { password: pw }),
    onSuccess: () => {
      toast.success(`Password reset. ${acc.username} was signed out everywhere.`);
      onDone();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <DialogContent
      title={`Reset password for ${acc.username}`}
      description="They will be signed out on every device and need the new password."
      footer={
        <>
          <Button variant="ghost" onClick={onDone}>
            Cancel
          </Button>
          <Button variant="primary" loading={m.isPending} disabled={!pw} onClick={() => m.mutate()}>
            Reset password
          </Button>
        </>
      }
    >
      <Field label="New password" htmlFor="rp">
        <Input id="rp" type="password" autoFocus value={pw} onChange={(e) => setPw(e.target.value)} autoComplete="new-password" />
      </Field>
    </DialogContent>
  );
}

function RolesSection({ roles, loading }: { roles: Role[]; loading: boolean }) {
  const [edit, setEdit] = useState<Role | "new" | null>(null);
  const qc = useQueryClient();
  const del = useMutation({
    mutationFn: (name: string) => api.del(`/roles/${seg(name)}`),
    onSuccess: () => qc.invalidateQueries({ queryKey: ["accounts", "roles"] }),
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <section className="space-y-3">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <h2 className="text-[14px] font-semibold">Roles</h2>
          <p className="text-[13px] text-muted">A role is a named set of permissions. The built-in ones can't be changed; make your own for special cases.</p>
        </div>
        <Button variant="outline" onClick={() => setEdit("new")}>
          <Plus /> New role
        </Button>
      </div>
      {loading ? <Skeleton className="h-24" /> : null}
      <div className="grid gap-3 lg:grid-cols-2">
        {roles.map((r) => (
          <Card key={r.name}>
            <CardHeader
              title={
                <span className="flex items-center gap-2">
                  {r.name} {r.builtin ? <Badge>built-in</Badge> : null}
                </span>
              }
              description={r.description || ROLE_BLURB[r.name]}
              actions={
                !r.builtin ? (
                  <>
                    <Button size="icon-sm" variant="ghost" aria-label={`Edit ${r.name}`} onClick={() => setEdit(r)}>
                      <Pencil />
                    </Button>
                    <Confirm
                      trigger={
                        <Button size="icon-sm" variant="ghost" aria-label={`Delete ${r.name}`}>
                          <Trash2 />
                        </Button>
                      }
                      title={`Delete the "${r.name}" role?`}
                      description="Roles still in use by an account can't be deleted."
                      confirmLabel="Delete"
                      danger
                      onConfirm={() => del.mutateAsync(r.name)}
                    />
                  </>
                ) : null
              }
            />
            <CardBody>
              <div className="flex flex-wrap gap-1">
                {r.capabilities.map((c) => (
                  <Badge key={c} className="font-mono">
                    {c}
                  </Badge>
                ))}
                {r.capabilities.length === 0 ? <span className="text-[13px] text-muted">No permissions</span> : null}
              </div>
            </CardBody>
          </Card>
        ))}
      </div>
      <Dialog open={!!edit} onOpenChange={(o) => !o && setEdit(null)}>
        {edit ? <RoleEditor role={edit === "new" ? null : edit} onDone={() => setEdit(null)} /> : null}
      </Dialog>
    </section>
  );
}

function RoleEditor({ role, onDone }: { role: Role | null; onDone: () => void }) {
  const { me } = useMe();
  const qc = useQueryClient();
  const [name, setName] = useState(role?.name ?? "");
  const [desc, setDesc] = useState(role?.description ?? "");
  const [caps, setCaps] = useState<string[]>(role?.capabilities ?? []);
  const all = useQuery({
    queryKey: ["capabilities"],
    queryFn: async () => (await api.get<{ capabilities: Capability[] }>("/capabilities")).capabilities,
    staleTime: 5 * 60_000,
  });
  const mine = useMemo(() => (all.data ?? []).filter((c) => me.capabilities.includes(c.name)), [all.data, me.capabilities]);
  const valid = /^[a-z0-9_-]{2,32}$/.test(name);
  const m = useMutation({
    mutationFn: () => api.put(`/roles/${seg(name)}`, { description: desc, capabilities: caps }),
    onSuccess: () => {
      toast.success("Role saved");
      qc.invalidateQueries({ queryKey: ["accounts", "roles"] });
      onDone();
    },
    onError: (e) => toast.error(errorMessage(e)),
  });
  return (
    <DialogContent
      wide
      title={role ? `Edit role “${role.name}”` : "New role"}
      description="You can only hand out permissions you have yourself."
      footer={
        <>
          <Button variant="ghost" onClick={onDone}>
            Cancel
          </Button>
          <Button variant="primary" loading={m.isPending} disabled={!valid} onClick={() => m.mutate()}>
            Save role
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        <div className="grid gap-4 sm:grid-cols-2">
          <Field
            label="Name"
            htmlFor="r-name"
            error={name && !valid ? "2–32 characters: lower-case letters, numbers, - and _" : undefined}
            help={role ? undefined : "For example: guest, helper"}
          >
            <Input id="r-name" value={name} disabled={!!role} onChange={(e) => setName(e.target.value)} />
          </Field>
          <Field label="Description" htmlFor="r-desc">
            <Input id="r-desc" value={desc} onChange={(e) => setDesc(e.target.value)} placeholder="What this role is for" />
          </Field>
        </div>
        <div className="grid gap-2 sm:grid-cols-2">
          {mine.map((c) => (
            <label key={c.name} className="flex items-start gap-2 text-[13px]">
              <input
                type="checkbox"
                className="mt-0.5 size-4 accent-[var(--color-accent)]"
                checked={caps.includes(c.name)}
                onChange={() => setCaps(caps.includes(c.name) ? caps.filter((x) => x !== c.name) : [...caps, c.name])}
              />
              <span>
                {c.description}
                <span className="block font-mono text-[11px] text-faint">{c.name}</span>
              </span>
            </label>
          ))}
        </div>
      </div>
    </DialogContent>
  );
}
