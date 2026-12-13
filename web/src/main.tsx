import { Component, StrictMode, type ReactNode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { Toaster } from "sonner";
import { AlertTriangle, RotateCw } from "lucide-react";
import { ApiError, errorMessage } from "@/lib/api";
import { AuthProvider, useAuth } from "@/lib/auth";
import { reloadOnceForChunkError } from "@/lib/chunk-reload";
import { queryKeyHashFn } from "@/lib/query-key";
import { initTheme, useTheme } from "@/lib/theme";
import { TooltipProvider } from "@/components/ui/tooltip";
import { Button } from "@/components/ui/button";
import { Spinner } from "@/components/ui/misc";
import { LoginPage, SetupPage } from "@/app/auth-pages";
import { router } from "@/app/router";
import "./styles.css";

initTheme();
window.addEventListener("vite:preloadError", (e) => {
  if (reloadOnceForChunkError()) e.preventDefault();
});

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      queryKeyHashFn,
      staleTime: 10_000,
      refetchOnWindowFocus: true,
      // Don't retry what won't change (permissions, missing things).
      retry: (n, e) => !(e instanceof ApiError && e.status >= 400 && e.status < 500) && n < 2,
    },
  },
});

function ThemedToaster() {
  const [theme] = useTheme();
  return <Toaster theme={theme} position="bottom-right" richColors closeButton toastOptions={{ className: "!font-sans" }} />;
}

function Gate() {
  const s = useAuth();
  switch (s.status) {
    case "loading":
      return (
        <div className="grid min-h-dvh place-items-center">
          <Spinner className="size-6" />
        </div>
      );
    case "error":
      return (
        <div className="grid min-h-dvh place-items-center px-4">
          <div className="w-full max-w-sm rounded-(--radius-card) border border-line bg-surface p-6 text-center">
            <div className="mx-auto mb-3 grid size-10 place-items-center rounded-[3px] bg-bad-soft text-bad">
              <AlertTriangle className="size-5" />
            </div>
            <h1 className="text-base font-semibold">Can&rsquo;t reach llbox</h1>
            <p className="mt-1 text-[13px] leading-relaxed text-muted">{errorMessage(s.error)}</p>
            <Button variant="primary" className="mt-4 w-full" onClick={s.retry}>
              <RotateCw /> Try again
            </Button>
          </div>
        </div>
      );
    case "setup":
      return <SetupPage />;
    case "signed-out":
      return <LoginPage />;
    default:
      return <RouterProvider router={router} />;
  }
}

class ErrorBoundary extends Component<{ children: ReactNode }, { error: unknown }> {
  state: { error: unknown } = { error: null };

  static getDerivedStateFromError(error: unknown) {
    return { error };
  }

  render() {
    if (this.state.error) {
      return (
        <div className="grid min-h-dvh place-items-center px-4">
          <div className="w-full max-w-sm rounded-[3px] border border-line bg-surface p-6 text-center">
            <div className="mx-auto mb-3 grid size-10 place-items-center rounded-[3px] bg-bad-soft text-bad">
              <AlertTriangle className="size-5" />
            </div>
            <h1 className="text-base font-semibold">Something went wrong</h1>
            <p className="mt-1 text-[13px] leading-relaxed text-muted">{errorMessage(this.state.error)}</p>
            <Button variant="primary" className="mt-4 w-full" onClick={() => window.location.reload()}>
              <RotateCw /> Reload page
            </Button>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <AuthProvider>
          <ErrorBoundary>
            <Gate />
          </ErrorBoundary>
        </AuthProvider>
        <ThemedToaster />
      </TooltipProvider>
    </QueryClientProvider>
  </StrictMode>,
);
