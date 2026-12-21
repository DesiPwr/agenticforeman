import { useEffect, useState } from "react";

export type Theme = "light" | "dark";

const key = "afm-theme";

// useTheme is light unless the operator chose dark, which is remembered.
export function useTheme(): [Theme, (t: Theme) => void] {
  const [theme, setTheme] = useState<Theme>(() => (localStorage.getItem(key) === "dark" ? "dark" : "light"));
  useEffect(() => {
    document.documentElement.classList.toggle("dark", theme === "dark");
    localStorage.setItem(key, theme);
  }, [theme]);
  return [theme, setTheme];
}
