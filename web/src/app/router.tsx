import { lazy, Suspense, type ComponentType } from "react";
import { createRootRoute, createRoute, createRouter, Link, retainSearchParams } from "@tanstack/react-router";
import { Empty, Skeleton } from "@/components/ui/misc";
import { Compass } from "lucide-react";
import { Shell } from "./shell";
import { HomePage } from "@/pages/home";

const pageFallback = (
  <div className="space-y-4">
    <Skeleton className="h-9 w-52" />
    <Skeleton className="h-64" />
  </div>
);

function lazyRoute(loader: () => Promise<ComponentType>) {
  const Comp = lazy(() => loader().then((c) => ({ default: c })));
  return function LazyRoute() {
    return (
      <Suspense fallback={pageFallback}>
        <Comp />
      </Suspense>
    );
  };
}

function lazyDetailRoute(loader: () => Promise<ComponentType<{ id: string }>>) {
  const Comp = lazy(() => loader().then((c) => ({ default: c })));
  return function LazyDetailRoute({ id }: { id: string }) {
    return (
      <Suspense fallback={pageFallback}>
        <Comp id={id} />
      </Suspense>
    );
  };
}

const PlaygroundPage = lazyRoute(() => import("@/pages/playground").then((m) => m.PlaygroundPage));
const ModelsPage = lazyRoute(() => import("@/pages/models").then((m) => m.ModelsPage));
const ModelDetailPage = lazyDetailRoute(() => import("@/pages/models/detail").then((m) => m.ModelDetailPage));
const FilesPage = lazyRoute(() => import("@/pages/files").then((m) => m.FilesPage));
const EnginesPage = lazyRoute(() => import("@/pages/engines").then((m) => m.EnginesPage));
const EngineDetailPage = lazyDetailRoute(() => import("@/pages/engines/detail").then((m) => m.EngineDetailPage));
const CatalogPage = lazyRoute(() => import("@/pages/catalog").then((m) => m.CatalogPage));
const ActivityPage = lazyRoute(() => import("@/pages/activity").then((m) => m.ActivityPage));
const NetworkPage = lazyRoute(() => import("@/pages/network").then((m) => m.NetworkPage));
const AccessPage = lazyRoute(() => import("@/pages/access").then((m) => m.AccessPage));
const SettingsPage = lazyRoute(() => import("@/pages/settings").then((m) => m.SettingsPage));
const DocsPage = lazyRoute(() => import("@/pages/docs").then((m) => m.DocsPage));
const DocsTopicPage = lazyDetailRoute(() => import("@/pages/docs").then((m) => m.DocsTopicPage));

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
const docsTopic = createRoute({
  getParentRoute: () => root,
  path: "/docs/$topic",
  component: function DocsTopicRoute() {
    const { topic } = docsTopic.useParams();
    return <DocsTopicPage id={topic} />;
  },
});

const tree = root.addChildren([
  r("/", HomePage),
  r("/playground", PlaygroundPage),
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
  r("/docs", DocsPage),
  docsTopic,
]);

export const router = createRouter({ routeTree: tree, defaultPreload: "intent", scrollRestoration: true });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
