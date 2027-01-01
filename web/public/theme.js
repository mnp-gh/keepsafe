{
  const key = "obsignet.theme";
  const night = matchMedia("(prefers-color-scheme: dark)");
  const apply = () => {
    let chosen = null;
    try {
      chosen = localStorage.getItem(key);
    } catch {
      chosen = null;
    }
    document.documentElement.dataset.theme = chosen === "light" || chosen === "dark" ? chosen : night.matches ? "dark" : "light";
  };
  apply();
  night.addEventListener("change", apply);
  addEventListener("storage", (event) => (event.key === key || event.key === null) && apply());
}
