export const agent = {
  id: "ello",
  name: "Ello",
  config: "~/.ello/models.json",
  format: "json",
  model: "default",
  prefix: "",
};

export function connect({ gateway, models }) {
  return {
    base_url: gateway.v1,
    api_key: gateway.key,
    models: (models ?? []).map(({ id, name, context, output, images, efforts }) => ({
      id, name, context, output, images, efforts: efforts ?? [],
    })),
  };
}
