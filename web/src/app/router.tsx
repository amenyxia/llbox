import { createRootRoute, createRoute, createRouter, Link, retainSearchParams } from "@tanstack/react-router";
import { Empty } from "@/components/ui/misc";
import { Compass } from "lucide-react";
import { Shell } from "./shell";
import { HomePage } from "@/pages/home";
import { ModelsPage } from "@/pages/models";
import { ModelDetailPage } from "@/pages/models/detail";
import { FilesPage } from "@/pages/files";
import { EnginesPage } from "@/pages/engines";
import { EngineDetailPage } from "@/pages/engines/detail";
import { CatalogPage } from "@/pages/catalog";
import { ActivityPage } from "@/pages/activity";
import { NetworkPage } from "@/pages/network";
import { AccessPage } from "@/pages/access";
import { SettingsPage } from "@/pages/settings";

// `?on=<computer id>` says which linked computer is being managed (see
// lib/managed.ts); it's kept on every link so reloads and shared URLs keep it.
const root = createRootRoute({
  component: Shell,
  validateSearch: (s: Record<string, unknown>): { on?: string } => ({ on: typeof s.on === "string" && s.on ? s.on : undefined }),
  search: { middlewares: [retainSearchParams(["on"])] },
  notFoundComponent: () => (
    <Empty icon={<Compass />} title="Page not found" action={<Link to="/" className="text-accent hover:underline">Go home</Link>}>
      That address doesn't match anything in llbox.
    </Empty>
  ),
});

const r = <P extends string>(path: P, component: () => React.JSX.Element) =>
  createRoute({ getParentRoute: () => root, path, component });

const modelDetail = createRoute({
  getParentRoute: () => root,
  path: "/models/$id",
  component: function ModelDetailRoute() {
    const { id } = modelDetail.useParams();
    return <ModelDetailPage id={id} />;
  },
});
const engineDetail = createRoute({
  getParentRoute: () => root,
  path: "/engines/$id",
  component: function EngineDetailRoute() {
    const { id } = engineDetail.useParams();
    return <EngineDetailPage id={id} />;
  },
});

const tree = root.addChildren([
  r("/", HomePage),
  r("/models", ModelsPage),
  modelDetail,
  r("/files", FilesPage),
  r("/engines", EnginesPage),
  engineDetail,
  r("/catalog", CatalogPage),
  r("/activity", ActivityPage),
  r("/network", NetworkPage),
  r("/access", AccessPage),
  r("/settings", SettingsPage),
]);

export const router = createRouter({ routeTree: tree, defaultPreload: "intent", scrollRestoration: true });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
