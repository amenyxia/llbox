import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider, hashKey } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { Toaster } from "sonner";
import { ApiError, getTarget } from "@/lib/api";
import { AuthProvider, useAuth } from "@/lib/auth";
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
      // Data from different computers never mixes: every query is cached per
      // computer being managed. Only sign-in state and the list of computers
      // are the same whichever one is selected.
      queryKeyHashFn: (key) => (key[0] === "auth" || key[0] === "mesh" ? hashKey(key) : hashKey([getTarget(), ...key])),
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
