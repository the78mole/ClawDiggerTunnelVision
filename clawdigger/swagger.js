// Starts Swagger UI on the page for trying out the API. A file of its own, because the page allows no scripts inside it.
window.addEventListener("load", () => {
  SwaggerUIBundle({
    url: "openapi.json",
    dom_id: "#page",
    deepLinking: true,
    validatorUrl: null,           // otherwise Swagger UI can ask a foreign server about the description
    persistAuthorization: false,  // the browser forgets the access token with the page
  });
});
