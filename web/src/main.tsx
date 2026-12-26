import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider } from "@tanstack/react-router";
import { DeviceLogin } from "./DeviceLogin";
import { ToastProvider } from "./components/Toasts";
import { router } from "./router";
import "./styles.css";

const path = window.location.pathname.replace(/\/+$/, "");
const isDeviceLogin = path === "/auth/device";

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 0,
      retry: false,
      refetchOnWindowFocus: false,
    },
  },
});

const container = document.getElementById("root");
if (!container) throw new Error("missing #root");

const root = createRoot(container);
root.render(
  <StrictMode>
    {isDeviceLogin ? (
      <DeviceLogin />
    ) : (
      <QueryClientProvider client={queryClient}>
        <ToastProvider>
          <RouterProvider router={router} />
        </ToastProvider>
      </QueryClientProvider>
    )}
  </StrictMode>,
);
