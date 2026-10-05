# swaggo swagger spec gen

To generate the golden API specification:

1. Install swag tool

    ```shell
    go install github.com/swaggo/swag/cmd/swag@latest
    ```

2. Generate the spec

    ```shell
    swag init -d . -ot json
    cp docs/swagger.json golden_swagger.json
    rm -r docs
    ```