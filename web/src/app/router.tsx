import { lazy, Suspense, type ComponentType } from "react";
import { createRootRoute, createRoute, createRouter, Link, retainSearchParams, type ErrorComponentProps } from "@tanstack/react-router";
import { AlertTriangle, Compass, RotateCw } from "lucide-react";
import { errorMessage } from "@/lib/api";
import { isChunkLoadError, reloadOnceForChunkError } from "@/lib/chunk-reload";
import { Button } from "@/components/ui/button";
import { Empty, Skeleton } from "@/components/ui/misc";
import { Shell } from "./shell";
import { HomePage } from "@/pages/home";

const pageFallback = (
  <div className="space-y-4">
    <Skeleton className="h-9 w-52" />
    <Skeleton className="h-64" />
  </div>
);

function lazyRoute(loader: () => Promise<ComponentType>) {
  const create = () =>
    lazy(() =>
      loader()
        .then((c) => ({ default: c }))
        .catch((err) => {
          if (isChunkLoadError(err) && reloadOnceForChunkError()) return new Promise<never>(() => {});
          Comp = create();
          throw err;
        }),
    );
  let Comp = create();
  return function LazyRoute() {
    return (
      <Suspense fallback={pageFallback}>
        <Comp />
      </Suspense>
    );
  };
}

function lazyDetailRoute(loader: () => Promise<ComponentType<{ id: string }>>) {
  const create = () =>
    lazy(() =>
      loader()
        .then((c) => ({ default: c }))
        .catch((err) => {
          if (isChunkLoadError(err) && reloadOnceForChunkError()) return new Promise<never>(() => {});
          Comp = create();
          throw err;
        }),
    );
  let Comp = create();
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

function RouteError({ error, reset }: ErrorComponentProps) {
  return (
    <div className="mx-auto my-12 w-full max-w-md rounded-[3px] border border-line bg-surface p-6 text-center">
      <div className="mx-auto mb-3 grid size-10 place-items-center rounded-[3px] bg-bad-soft text-bad">
        <AlertTriangle className="size-5" />
      </div>
      <h1 className="text-base font-semibold">Couldn&rsquo;t load this page</h1>
      <p className="mt-1 text-[13px] leading-relaxed text-muted">{errorMessage(error)}</p>
      <div className="mt-4 flex items-center justify-center gap-2">
        <Button variant="secondary" onClick={reset}>
          Try again
        </Button>
        <Button variant="primary" onClick={() => window.location.reload()}>
          <RotateCw /> Reload page
        </Button>
      </div>
    </div>
  );
}

export const router = createRouter({
  routeTree: tree,
  defaultPreload: "intent",
  scrollRestoration: true,
  defaultErrorComponent: RouteError,
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
