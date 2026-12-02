import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { Toaster } from "sonner";
import { ApiError } from "@/lib/api";
import { AuthProvider, useAuth } from "@/lib/auth";
import { queryKeyHashFn } from "@/lib/query-key";
import { initTheme } from "@/lib/theme";
import { TooltipProvider } from "@/components/ui/tooltip";
import { Spinner } from "@/components/ui/misc";
import { LoginPage, SetupPage } from "@/app/auth-pages";
import { router } from "@/app/router";
import "./styles.css";

initTheme();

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

function Gate() {
  const s = useAuth();
  switch (s.status) {
    case "loading":
      return (
        <div className="grid min-h-dvh place-items-center">
          <Spinner className="size-6" />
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

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <TooltipProvider>
        <AuthProvider>
          <Gate />
        </AuthProvider>
        <Toaster position="bottom-right" richColors closeButton toastOptions={{ className: "!font-sans" }} />
      </TooltipProvider>
    </QueryClientProvider>
  </StrictMode>,
);
